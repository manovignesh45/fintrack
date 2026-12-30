import 'react-native-gesture-handler';
import { ThemeProvider, useTheme } from '@/src/context/ThemeContext';
import { useThemeColors } from '@/src/theme/colors';
import { Stack, useRouter, useSegments, useRootNavigationState } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { BottomSheetModalProvider } from '@gorhom/bottom-sheet';
import React, { useEffect, useRef } from 'react';
import { View, Text, TouchableOpacity, Modal, ActivityIndicator } from 'react-native';
import { Ionicons } from '@expo/vector-icons';
import 'react-native-reanimated';
import '../global.css';

import { AuthProvider, useAuth } from '@/src/context/AuthContext';
import { LedgerProvider, useLedgers } from '@/src/context/LedgerContext';
import { AppLockProvider, useAppLock } from '@/src/context/AppLockContext';
import { EditToggle } from '@/src/components/ui/EditToggle';
import { Input } from '@/src/components/ui/Input';
import { Button } from '@/src/components/ui/Button';
import { useToast } from '@/src/context/ToastContext';

function HeaderLeft() {
  const { ledgers, activeLedger, switchLedger, createLedger } = useLedgers();
  const { editMode } = useAuth();
  const { showToast } = useToast();
  const [menuVisible, setMenuVisible] = React.useState(false);
  const [creating, setCreating] = React.useState(false);
  const [newLedgerName, setNewLedgerName] = React.useState('');
  const [saving, setSaving] = React.useState(false);
  const [createError, setCreateError] = React.useState<string | undefined>();
  const router = useRouter();
  const segments = useSegments();
  
  // Show back button if we are not on the root tabs screen
  const canGoBack = segments.length > 1 && segments[0] !== '(tabs)';

  const closeMenu = () => {
    if (saving) return;
    setMenuVisible(false);
    setCreating(false);
    setNewLedgerName('');
    setCreateError(undefined);
  };

  const handleCreateLedger = async () => {
    const name = newLedgerName.trim();
    if (!name || saving) return;
    setSaving(true);
    setCreateError(undefined);
    try {
      await createLedger(name);
      setMenuVisible(false);
      setCreating(false);
      setNewLedgerName('');
      showToast(`Ledger "${name}" created`);
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : 'Failed to create ledger');
    } finally {
      setSaving(false);
    }
  };

  return (
    <View className="flex-row items-center ml-4 relative">
      <Text className="text-lg font-bold text-gray-900 dark:text-white mr-2">FinTrack</Text>
      {activeLedger && (
        <TouchableOpacity 
          onPress={() => setMenuVisible(true)}
          className="flex-row items-center px-2 py-0.5 bg-blue-100 dark:bg-blue-900/40 rounded-full border border-blue-200 dark:border-blue-800"
        >
          <Text className="text-[10px] uppercase font-bold text-blue-700 dark:text-blue-300 mr-1">
            {activeLedger.name}
          </Text>
          <Ionicons name="caret-down" size={10} color="#1d4ed8" className="dark:text-blue-300" />
        </TouchableOpacity>
      )}

      {menuVisible && (
        <Modal transparent animationType="fade" visible={menuVisible} onRequestClose={closeMenu}>
          <TouchableOpacity 
            style={{ flex: 1, backgroundColor: 'rgba(0,0,0,0.2)' }} 
            activeOpacity={1} 
            onPress={closeMenu}
          >
            {/* The form replaces the list in this same top-anchored panel, so
                the keyboard never covers it and no second Modal is needed. */}
            <View 
              className={`absolute top-14 bg-white dark:bg-gray-800 rounded-lg shadow-xl overflow-hidden border border-gray-200 dark:border-gray-700 ${
                creating ? 'left-4 right-4' : 'left-24 w-48'
              }`}
              onStartShouldSetResponder={() => true}
            >
              {creating ? (
                <View className="p-4">
                  <Text className="text-base font-semibold text-gray-900 dark:text-white mb-3">Create New Ledger</Text>
                  <Input
                    label="Ledger name"
                    placeholder="e.g. Office, Vacation"
                    value={newLedgerName}
                    onChangeText={(text) => { setNewLedgerName(text); setCreateError(undefined); }}
                    error={createError}
                    autoFocus
                    maxLength={100}
                    editable={!saving}
                    returnKeyType="done"
                    onSubmitEditing={handleCreateLedger}
                  />
                  <View className="flex-row gap-2">
                    <View className="flex-1">
                      <Button title="Cancel" variant="secondary" onPress={closeMenu} disabled={saving} />
                    </View>
                    <View className="flex-1">
                      <Button title="Create" onPress={handleCreateLedger} loading={saving} disabled={!newLedgerName.trim()} />
                    </View>
                  </View>
                </View>
              ) : (
                <>
                  <View className="px-4 py-2 border-b border-gray-100 dark:border-gray-700">
                    <Text className="text-xs text-gray-500 dark:text-gray-400">Switch Ledger</Text>
                  </View>
                  <View className="py-1 bg-white dark:bg-gray-800">
                    {ledgers.map((l) => (
                      <TouchableOpacity
                        key={l.id}
                        onPress={() => { switchLedger(l.id.toString()); closeMenu(); }}
                        className="flex-row justify-between items-center px-4 py-2.5"
                      >
                        <Text className="text-sm text-gray-700 dark:text-gray-300 capitalize">{l.name}</Text>
                        {activeLedger?.id === l.id && <Ionicons name="checkmark" size={16} color="#2563eb" />}
                      </TouchableOpacity>
                    ))}
                  </View>
                  {editMode && (
                    <View className="border-t border-gray-100 dark:border-gray-700 py-1">
                      <TouchableOpacity
                        onPress={() => setCreating(true)}
                        className="flex-row items-center gap-2 px-4 py-2.5"
                      >
                        <Ionicons name="add" size={16} color="#2563eb" />
                        <Text className="text-sm font-medium text-blue-600 dark:text-blue-400">Create Ledger</Text>
                      </TouchableOpacity>
                    </View>
                  )}
                </>
              )}
            </View>
          </TouchableOpacity>
        </Modal>
      )}
    </View>
  );
}

function HeaderRight() {
  const { editMode, setEditMode, user, logout } = useAuth();
  const { lockEnabled, lockNow } = useAppLock();
  const { theme, setTheme } = useTheme();
  const router = useRouter();
  const [menuVisible, setMenuVisible] = React.useState(false);
  const [menuView, setMenuView] = React.useState<'main' | 'settings' | 'theme'>('main');
  const initials = user?.username ? user.username.slice(0, 2).toUpperCase() : '?';

  return (
    <View className="flex-row items-center gap-3 mr-4">
      <EditToggle value={editMode} onValueChange={setEditMode} />
      <TouchableOpacity
        onPress={() => setMenuVisible(true)}
        className="w-8 h-8 rounded-full bg-blue-600 items-center justify-center"
      >
        <Text className="text-white text-xs font-bold">{initials}</Text>
      </TouchableOpacity>

      <React.Fragment>
        {menuVisible && (
          <Modal transparent animationType="fade" visible={menuVisible} onRequestClose={() => setMenuVisible(false)}>
            <TouchableOpacity 
              style={{ flex: 1, backgroundColor: 'rgba(0,0,0,0.2)' }} 
              activeOpacity={1} 
              onPress={() => { setMenuVisible(false); setTimeout(() => setMenuView('main'), 200); }}
            >
              <View 
                className="absolute top-14 right-4 w-48 bg-white dark:bg-gray-800 rounded-lg shadow-xl overflow-hidden border border-gray-200 dark:border-gray-700"
                onStartShouldSetResponder={() => true}
              >
                {menuView === 'main' && (
                  <>
                    <View className="px-4 py-3 border-b border-gray-100 dark:border-gray-700">
                      <Text className="text-xs text-gray-500 dark:text-gray-400">Signed in as</Text>
                      <Text className="text-sm font-semibold text-gray-800 dark:text-gray-100 mt-0.5" numberOfLines={1}>{user?.username}</Text>
                    </View>
                    <TouchableOpacity
                      onPress={() => setMenuView('settings')}
                      className="flex-row justify-between items-center px-4 py-3 border-b border-gray-100 dark:border-gray-700 bg-white dark:bg-gray-800"
                    >
                      <Text className="text-sm text-gray-700 dark:text-gray-300">Settings</Text>
                      <Ionicons name="chevron-forward" size={16} color="#9ca3af" />
                    </TouchableOpacity>
                    <TouchableOpacity
                      onPress={() => {
                        setMenuVisible(false);
                        setMenuView('main');
                        router.push('/more');
                      }}
                      className="flex-row justify-between items-center px-4 py-3 border-b border-gray-100 dark:border-gray-700 bg-white dark:bg-gray-800"
                    >
                      <Text className="text-sm text-gray-700 dark:text-gray-300">More</Text>
                      <Ionicons name="chevron-forward" size={16} color="#9ca3af" />
                    </TouchableOpacity>
                    {lockEnabled ? (
                      <>
                        {/* App lock is on: the primary action locks (keeps the
                            session, returns to the PIN/biometric screen). */}
                        <TouchableOpacity
                          onPress={() => {
                            setMenuVisible(false);
                            setMenuView('main');
                            lockNow();
                          }}
                          className="flex-row items-center gap-2 px-4 py-3 border-b border-gray-100 dark:border-gray-700 bg-white dark:bg-gray-800"
                        >
                          <Ionicons name="lock-closed-outline" size={16} color="#4b5563" />
                          <Text className="text-sm text-gray-700 dark:text-gray-300">Lock</Text>
                        </TouchableOpacity>
                        <TouchableOpacity
                          onPress={async () => {
                            setMenuVisible(false);
                            setMenuView('main');
                            await logout({ clearLock: true });
                            router.replace('/login');
                          }}
                          className="px-4 py-3 bg-white dark:bg-gray-800"
                        >
                          <Text className="text-sm text-red-600 dark:text-red-500">Switch account</Text>
                        </TouchableOpacity>
                      </>
                    ) : (
                      <TouchableOpacity
                        onPress={async () => {
                          setMenuVisible(false);
                          setMenuView('main');
                          await logout({ clearLock: true });
                          router.replace('/login');
                        }}
                        className="px-4 py-3 bg-white dark:bg-gray-800"
                      >
                        <Text className="text-sm text-red-600 dark:text-red-500">Logout</Text>
                      </TouchableOpacity>
                    )}
                  </>
                )}
                {menuView === 'settings' && (
                  <>
                    <TouchableOpacity
                      onPress={() => setMenuView('main')}
                      className="flex-row items-center gap-2 px-4 py-3 border-b border-gray-100 dark:border-gray-700 bg-gray-50 dark:bg-gray-700"
                    >
                      <Ionicons name="chevron-back" size={16} color="#9ca3af" />
                      <Text className="text-sm text-gray-600 dark:text-gray-300">Back</Text>
                    </TouchableOpacity>
                    <TouchableOpacity
                      onPress={() => setMenuView('theme')}
                      className="flex-row justify-between items-center px-4 py-3 bg-white dark:bg-gray-800"
                    >
                      <Text className="text-sm text-gray-700 dark:text-gray-300">Theme</Text>
                      <Ionicons name="chevron-forward" size={16} color="#9ca3af" />
                    </TouchableOpacity>
                  </>
                )}
                {menuView === 'theme' && (
                  <>
                    <TouchableOpacity
                      onPress={() => setMenuView('settings')}
                      className="flex-row items-center gap-2 px-4 py-3 border-b border-gray-100 dark:border-gray-700 bg-gray-50 dark:bg-gray-700"
                    >
                      <Ionicons name="chevron-back" size={16} color="#9ca3af" />
                      <Text className="text-sm text-gray-600 dark:text-gray-300">Back</Text>
                    </TouchableOpacity>
                    <View className="py-2 bg-white dark:bg-gray-800">
                      {(['system', 'light', 'dark'] as const).map((t) => (
                        <TouchableOpacity
                          key={t}
                          onPress={() => { setTheme(t); setMenuVisible(false); setTimeout(() => setMenuView('main'), 200); }}
                          className="flex-row justify-between items-center px-4 py-2.5"
                        >
                          <Text className="text-sm text-gray-700 dark:text-gray-300 capitalize">{t}</Text>
                          {theme === t && <Ionicons name="checkmark" size={16} color="#2563eb" />}
                        </TouchableOpacity>
                      ))}
                    </View>
                  </>
                )}
              </View>
            </TouchableOpacity>
          </Modal>
        )}
      </React.Fragment>
    </View>
  );
}

function AuthGate({ children }: { children: React.ReactNode }) {
  const { isAuthenticated, loading: authLoading } = useAuth();
  const { loading: ledgerLoading } = useLedgers();
  const { lockEnabled, isLocked, loading: lockLoading } = useAppLock();
  const segments = useSegments();
  const router = useRouter();
  const colors = useThemeColors();
  const rootNavigationState = useRootNavigationState();
  const prevAuthRef = useRef<boolean | null>(null);

  useEffect(() => {
    if (authLoading || ledgerLoading || lockLoading) return;
    if (!rootNavigationState?.key) return; // Wait for navigator to be ready

    if (prevAuthRef.current === true && !isAuthenticated) {
      // Offline DB is removed, so no local data to clear.
    }
    prevAuthRef.current = isAuthenticated;

    const inAuthGroup = segments[0] === 'login';
    const inLock = segments[0] === 'lock';
    const shouldLock = isAuthenticated && lockEnabled && isLocked;

    if (!isAuthenticated && !inAuthGroup) {
      setTimeout(() => router.replace('/login'), 0);
    } else if (isAuthenticated && inAuthGroup) {
      // Just authenticated: honor a pending lock, otherwise enter the app.
      setTimeout(() => router.replace(shouldLock ? '/lock' : '/'), 0);
    } else if (shouldLock && !inLock) {
      setTimeout(() => router.replace('/lock'), 0);
    } else if (!shouldLock && inLock) {
      setTimeout(() => router.replace('/'), 0);
    }
  }, [isAuthenticated, authLoading, ledgerLoading, lockLoading, lockEnabled, isLocked, segments, rootNavigationState?.key]);

  return (
    <View style={{ flex: 1 }}>
      {children}
      {(authLoading || ledgerLoading || lockLoading) && (
        <View style={{ position: 'absolute', top: 0, left: 0, right: 0, bottom: 0, justifyContent: 'center', alignItems: 'center', backgroundColor: colors.background }}>
          <ActivityIndicator size="large" color="#2563eb" />
        </View>
      )}
    </View>
  );
}



function RootContent() {
  const { theme } = useTheme();
  const colors = useThemeColors();

  return (
      <AuthProvider>
        <LedgerProvider>
          <AppLockProvider>
          <AuthGate>
            <Stack
            screenOptions={{
              headerStyle: { backgroundColor: colors.headerBg },
              headerTintColor: colors.headerText,
              headerTitleStyle: { fontWeight: 'bold' },
              headerLeft: () => <HeaderLeft />,
              headerRight: () => <HeaderRight />,
              headerTitle: '',
            }}
          >
            <Stack.Screen 
              name="(tabs)" 
              options={{ headerShown: true }} 
            />
            <Stack.Screen name="login" options={{ headerShown: false }} />
            <Stack.Screen name="lock" options={{ headerShown: false, gestureEnabled: false }} />
            <Stack.Screen name="security/pin" options={{ headerShown: false }} />
            {/* Form/sub screens render their own inline header, so the global
                Stack header is hidden to avoid the double-header stack. */}
            <Stack.Screen name="add" options={{ headerShown: true }} />
            <Stack.Screen name="quick-notes" options={{ headerShown: true }} />
            <Stack.Screen name="edit/[id]" options={{ headerShown: true }} />
            <Stack.Screen name="accounts/[id]" options={{ headerShown: true }} />
            <Stack.Screen name="categories/index" options={{ headerShown: true }} />
            <Stack.Screen name="categories/new" options={{ headerShown: true }} />
            <Stack.Screen name="categories/[catId]/sub/new" options={{ headerShown: true }} />
            <Stack.Screen name="templates/new" options={{ headerShown: true }} />
            <Stack.Screen name="templates/[id]/edit" options={{ headerShown: true }} />
            <Stack.Screen name="payment-methods/index" options={{ headerShown: true }} />
            <Stack.Screen name="tally" options={{ headerShown: true }} />
            <Stack.Screen name="commitments/index" options={{ headerShown: true }} />
            <Stack.Screen name="commitments/new" options={{ headerShown: true }} />
            <Stack.Screen name="commitments/[id]/edit" options={{ headerShown: true }} />
            <Stack.Screen name="summary/charts" options={{ headerShown: true }} />
            <Stack.Screen name="more" options={{ headerShown: true }} />
          </Stack>
        </AuthGate>
        <StatusBar style={theme === 'system' ? 'auto' : theme} />
          </AppLockProvider>
        </LedgerProvider>
      </AuthProvider>
  );
}

import { GestureHandlerRootView } from 'react-native-gesture-handler';
import { SafeAreaProvider } from 'react-native-safe-area-context';
import { ToastProvider } from '@/src/context/ToastContext';

export default function RootLayout() {
  return (
    <GestureHandlerRootView style={{ flex: 1 }}>
      <SafeAreaProvider>
        <ThemeProvider>
          <ToastProvider>
            <BottomSheetModalProvider>
              <RootContent />
            </BottomSheetModalProvider>
          </ToastProvider>
        </ThemeProvider>
      </SafeAreaProvider>
    </GestureHandlerRootView>
  );
}
