package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/fintrack/backend/internal/models"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
)

const (
	// accessTokenTTL is for clients without a refresh token (the web app).
	accessTokenTTL = 72 * time.Hour
	// deviceAccessTokenTTL is short because a remembered device renews it, and
	// because it bounds how long a revoked session keeps working.
	deviceAccessTokenTTL = time.Hour
	// refreshTokenTTL slides: every refresh pushes the expiry out again.
	refreshTokenTTL = 30 * 24 * time.Hour
)

func signAccessToken(user models.User, ttl time.Duration) (string, error) {
	claims := &Claims{
		UserID:   user.ID,
		Username: user.Username,
		Role:     user.Role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(signingKey())
}

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// createRefreshToken starts a device session and returns the raw token, which is
// never stored. It also clears out the user's expired sessions.
func (h *AccountHandler) createRefreshToken(ctx context.Context, userID int) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)

	if _, err := h.db.Exec(ctx, `DELETE FROM refresh_tokens WHERE user_id = $1 AND expires_at <= NOW()`, userID); err != nil {
		return "", err
	}
	_, err := h.db.Exec(ctx,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`,
		userID, hashRefreshToken(token), time.Now().Add(refreshTokenTTL))
	return token, err
}

// setPassword updates a password and ends every remembered device session in one
// transaction. It reports whether the user exists.
func (h *AccountHandler) setPassword(ctx context.Context, userID int, passwordHash string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	res, err := tx.Exec(ctx, `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, passwordHash, userID)
	if err != nil {
		return false, err
	}
	if res.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM refresh_tokens WHERE user_id = $1`, userID); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// Refresh exchanges a refresh token for a new access token and extends the
// session. The refresh token itself is not rotated: on a flaky mobile connection
// a lost response would otherwise sign the user out.
//
// Only a missing or expired session returns 401. Database trouble is a 500, so
// clients never mistake an outage for a sign-out.
func (h *AccountHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	var req models.RefreshReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RefreshToken == "" {
		writeError(w, http.StatusBadRequest, "Refresh token is required")
		return
	}

	var user models.User
	var prefsBytes []byte
	err := h.db.QueryRow(r.Context(), `
		UPDATE refresh_tokens rt
		SET expires_at = $2, last_used_at = NOW()
		FROM users u
		WHERE rt.token_hash = $1 AND rt.expires_at > NOW() AND u.id = rt.user_id
		RETURNING u.id, u.username, u.role, u.preferences, u.created_at, u.updated_at`,
		hashRefreshToken(req.RefreshToken), time.Now().Add(refreshTokenTTL)).
		Scan(&user.ID, &user.Username, &user.Role, &prefsBytes, &user.CreatedAt, &user.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "Session expired. Please log in again.")
		return
	}
	if err != nil {
		writeInternalError(w, err, "Failed to refresh session")
		return
	}
	if len(prefsBytes) > 0 {
		_ = json.Unmarshal(prefsBytes, &user.Preferences)
	}

	token, err := signAccessToken(user, deviceAccessTokenTTL)
	if err != nil {
		writeInternalError(w, err, "Failed to generate token")
		return
	}
	writeJSON(w, http.StatusOK, models.AuthRes{Token: token, User: user})
}

// Logout ends one device session. It is idempotent and needs no access token, so
// it works even when that has expired.
func (h *AccountHandler) Logout(w http.ResponseWriter, r *http.Request) {
	var req models.RefreshReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RefreshToken == "" {
		writeError(w, http.StatusBadRequest, "Refresh token is required")
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM refresh_tokens WHERE token_hash = $1`, hashRefreshToken(req.RefreshToken)); err != nil {
		writeInternalError(w, err, "Failed to log out")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
