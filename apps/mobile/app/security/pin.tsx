import { useEffect, useState } from 'react';
import { Text, TouchableOpacity, View } from 'react-native';
import { useLocalSearchParams, useRouter } from 'expo-router';
import { Ionicons } from '@expo/vector-icons';
import { KeyboardScreen } from '@/src/components/ui/FormScreen';
import { ScreenHeader } from '@/src/components/ui/ScreenHeader';
import { Button } from '@/src/components/ui/Button';
import { PinPad } from '@/src/components/PinPad';
import { useAuth } from '@/src/context/AuthContext';
import { useToast } from '@/src/context/ToastContext';
import { usePinCheck } from '@/src/hooks/usePinCheck';
import {
  authenticateBiometric,
  clearPin,
  getBiometricCapability,
  isPinSet,
  setBiometricEnabled,
  setPin,
  verifyPin,
  type BiometricCapability,
} from '@/src/lib/appLock';
import { isWeakPin } from '@/src/lib/pinPolicy';

type Phase = 'loading' | 'current' | 'new' | 'confirm' | 'biometric';

/**
 * Everything that changes the lock goes through here:
 *  - default:              create a PIN, or change it (asks for the current one)
 *  - mode=onboarding:      same, offered after a password login; can be skipped
 *  - mode=disable:         current PIN, then turn App Lock off
 *  - mode=biometric:       current PIN, then turn biometrics on
 */
export default function PinScreen() {
  const router = useRouter();
  const { mode } = useLocalSearchParams<{ mode?: 'onboarding' | 'disable' | 'biometric' }>();
  const { user } = useAuth();
  const { showToast } = useToast();
  const pinCheck = usePinCheck(verifyPin);
  const [phase, setPhase] = useState<Phase>('loading');
  const [firstEntry, setFirstEntry] = useState('');
  const [error, setError] = useState<string | undefined>();
  const [biometric, setBiometric] = useState<BiometricCapability | null>(null);
  const [enabling, setEnabling] = useState(false);
  const [changing, setChanging] = useState(false);
  const onboarding = mode === 'onboarding';

  useEffect(() => {
    getBiometricCapability().then(setBiometric).catch(() => {});
    // If storage can't be read, ask for the current PIN rather than allow a new one.
    isPinSet().then(
      (set) => {
        setChanging(set);
        setPhase(set ? 'current' : 'new');
      },
      () => setPhase('current')
    );
  }, []);

  const finish = () => (onboarding || !router.canGoBack() ? router.replace('/') : router.back());

  const enableBiometric = async () => {
    setEnabling(true);
    try {
      const label = biometric?.label ?? 'Biometrics';
      const { success, lockedOut } = await authenticateBiometric(`Confirm ${label}`, 'Cancel');
      if (!success) {
        if (lockedOut) showToast('Too many failed scans. Try again later.', 'error');
        return;
      }
      await setBiometricEnabled(true);
      showToast(`${label} enabled`);
      finish();
    } catch {
      showToast("Couldn't enable biometrics", 'error');
    } finally {
      setEnabling(false);
    }
  };

  const handleCurrent = async (pin: string) => {
    if (!(await pinCheck.check(pin))) return false;
    if (mode === 'disable') {
      await clearPin();
      showToast('App Lock turned off', 'info');
      finish();
    } else {
      setPhase(mode === 'biometric' ? 'biometric' : 'new');
    }
    return true;
  };

  const handleNew = async (pin: string) => {
    if (isWeakPin(pin)) {
      setError('Too easy to guess. Choose another PIN.');
      return false;
    }
    setError(undefined);
    setFirstEntry(pin);
    setPhase('confirm');
    return true;
  };

  const handleConfirm = async (pin: string) => {
    const again = (message: string) => {
      setFirstEntry('');
      setPhase('new');
      setError(message);
      return false;
    };
    if (pin !== firstEntry) return again('PINs did not match. Try again.');
    if (!user) return false;
    try {
      await setPin(pin, user.id);
    } catch {
      return again("Couldn't save the PIN. Try again.");
    }
    showToast('PIN saved');
    // Changing a PIN keeps the biometric setting, so only offer it on first setup.
    if (biometric?.available && !changing) setPhase('biometric');
    else finish();
    return true;
  };

  const label = biometric?.label ?? 'Biometrics';
  const title =
    mode === 'disable' ? 'Turn off App Lock' : mode === 'biometric' ? `Unlock with ${label}` : 'App Lock PIN';

  return (
    <KeyboardScreen>
      {onboarding ? (
        <View className="flex-row justify-end px-4 pt-2 pb-2">
          <TouchableOpacity onPress={finish} hitSlop={10} accessibilityLabel="Skip PIN setup">
            <Text className="text-sm font-medium text-blue-600 dark:text-blue-400">Skip</Text>
          </TouchableOpacity>
        </View>
      ) : (
        <ScreenHeader title={title} onBack={finish} />
      )}
      <View className="flex-1 justify-center px-6">
        {phase === 'current' && (
          <PinPad
            title="Enter current PIN"
            subtitle="Confirm your PIN to continue"
            error={pinCheck.message}
            disabled={pinCheck.waiting}
            onComplete={handleCurrent}
          />
        )}
        {phase === 'new' && (
          <PinPad
            title={onboarding ? 'Unlock faster next time' : 'Choose a new PIN'}
            subtitle="Pick a 4-digit PIN to open FinTrack without your password"
            error={error}
            onComplete={handleNew}
          />
        )}
        {phase === 'confirm' && (
          <PinPad title="Confirm PIN" subtitle="Re-enter your new PIN" onComplete={handleConfirm} />
        )}
        {phase === 'biometric' && (
          <View className="items-center">
            <View className="w-20 h-20 rounded-full bg-blue-50 dark:bg-blue-900/30 items-center justify-center mb-5">
              <Ionicons name="finger-print" size={40} color="#2563eb" />
            </View>
            <Text className="text-xl font-semibold text-gray-800 dark:text-gray-100 mb-2">Unlock with {label}?</Text>
            <Text className="text-sm text-gray-500 dark:text-gray-400 text-center mb-8 px-4">
              Anyone whose {label.toLowerCase()} is registered on this phone will be able to open FinTrack. Your PIN will still work.
            </Text>
            <View className="w-full gap-3">
              <Button title={`Enable ${label}`} onPress={enableBiometric} loading={enabling} />
              <Button title="Not now" variant="secondary" onPress={finish} disabled={enabling} />
            </View>
          </View>
        )}
      </View>
    </KeyboardScreen>
  );
}
