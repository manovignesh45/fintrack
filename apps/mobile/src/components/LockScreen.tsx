import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, AppState, BackHandler, Modal, Text, TouchableOpacity, View } from 'react-native';
import { Ionicons } from '@expo/vector-icons';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useAuth } from '@/src/context/AuthContext';
import { useAppLock } from '@/src/context/AppLockContext';
import { PinPad } from '@/src/components/PinPad';
import { usePinCheck } from '@/src/hooks/usePinCheck';
import { getBiometricCapability } from '@/src/lib/appLock';
import { useThemeColors } from '@/src/theme/colors';

/**
 * Lock screen. A Modal rather than a route, so it sits above any open dialog and
 * whatever the user was doing underneath (a half-filled form) is still there after
 * unlocking.
 */
export function LockScreen() {
  return (
    <Modal
      visible
      animationType="none"
      statusBarTranslucent
      navigationBarTranslucent
      // Android back leaves the app; it must never dismiss the lock.
      onRequestClose={() => BackHandler.exitApp()}
    >
      <LockContent />
    </Modal>
  );
}

function LockContent() {
  const insets = useSafeAreaInsets();
  const colors = useThemeColors();
  const { logout, user } = useAuth();
  const { unlockWithPin, unlockWithBiometric, biometricEnabled, autoPrompt } = useAppLock();
  const { check, message, setMessage, waiting } = usePinCheck(unlockWithPin);
  const [biometricReady, setBiometricReady] = useState(false);
  const prompting = useRef(false);

  const tryBiometric = useCallback(async () => {
    if (prompting.current) return;
    prompting.current = true;
    try {
      const { lockedOut } = await unlockWithBiometric();
      if (lockedOut) setMessage('Too many failed scans. Enter your PIN.');
    } catch {
      // Unavailable — the PIN pad is right here.
    } finally {
      prompting.current = false;
    }
  }, [unlockWithBiometric, setMessage]);

  // Offer biometrics when the lock appears, and again each time the user comes
  // back to a locked app. Only a real trip to the background counts: the prompt
  // itself makes iOS report "inactive", which would otherwise loop.
  useEffect(() => {
    if (!biometricEnabled) return;
    let mounted = true;
    let ready = false;
    let wasInBackground = false;
    getBiometricCapability()
      .then((cap) => {
        if (!mounted) return;
        ready = cap.available;
        setBiometricReady(ready);
        if (ready && autoPrompt && AppState.currentState === 'active') tryBiometric();
      })
      .catch(() => {});
    const sub = AppState.addEventListener('change', (next) => {
      if (next === 'background') {
        wasInBackground = true;
      } else if (next === 'active' && wasInBackground) {
        wasInBackground = false;
        if (ready) tryBiometric();
      }
    });
    return () => {
      mounted = false;
      sub.remove();
    };
  }, [biometricEnabled, autoPrompt, tryBiometric]);

  const confirmPasswordLogin = () =>
    Alert.alert('Log in with password?', 'This signs you out and removes your PIN. You can set a new one after logging in.', [
      { text: 'Cancel', style: 'cancel' },
      { text: 'Continue', style: 'destructive', onPress: () => logout({ clearLock: true }) },
    ]);

  return (
    <View
      className="flex-1 bg-gray-50 dark:bg-gray-900"
      style={{ paddingTop: insets.top, paddingBottom: insets.bottom }}
    >
      <View className="flex-1 justify-center px-6">
        <View className="items-center mb-8">
          <View className="w-16 h-16 rounded-2xl bg-blue-600 dark:bg-blue-500 items-center justify-center mb-3">
            <Ionicons name="lock-closed" size={30} color="#ffffff" />
          </View>
          <Text className="text-base text-gray-500 dark:text-gray-400">
            {user?.username ? `Welcome back, ${user.username}` : 'FinTrack is locked'}
          </Text>
        </View>

        <PinPad
          title="Enter PIN"
          subtitle="Enter your 4-digit PIN to unlock"
          error={message}
          disabled={waiting}
          onComplete={check}
          bottomLeft={
            biometricEnabled && biometricReady ? (
              <TouchableOpacity
                onPress={tryBiometric}
                accessibilityLabel="Unlock with biometrics"
                className="items-center justify-center rounded-full"
                style={{ width: 68, height: 68 }}
              >
                <Ionicons name="finger-print" size={30} color={colors.iconActive} />
              </TouchableOpacity>
            ) : null
          }
        />
      </View>

      <View className="items-center pb-4">
        <TouchableOpacity onPress={confirmPasswordLogin} activeOpacity={0.7} className="py-3 px-6">
          <Text className="text-sm font-medium text-blue-600 dark:text-blue-400">
            Forgot PIN? Log in with password
          </Text>
        </TouchableOpacity>
      </View>
    </View>
  );
}
