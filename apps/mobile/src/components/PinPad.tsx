import { useRef, useState } from 'react';
import { View, Text, TouchableOpacity, Animated } from 'react-native';
import { Ionicons } from '@expo/vector-icons';
import * as Haptics from 'expo-haptics';
import { useThemeColors } from '../theme/colors';

export const PIN_LENGTH = 4;

interface PinPadProps {
  /** Title shown above the dots, e.g. "Enter PIN". */
  title: string;
  /** Optional secondary line under the title. */
  subtitle?: string;
  /** Message under the dots, rendered in red. */
  error?: string;
  /** Called with a full PIN. Resolve false to reject it (shakes the dots). Input is
   *  ignored until it settles, then the digits are cleared either way. */
  onComplete: (pin: string) => Promise<boolean>;
  /** Optional bottom-left key (e.g. a biometric button). */
  bottomLeft?: React.ReactNode;
  /** Disable input (e.g. while verifying). */
  disabled?: boolean;
}

/**
 * Reusable 4-digit PIN entry: masked dot indicators + a numeric keypad. Shared by
 * the lock screen and the PIN setup/change flow. Owns only the in-progress digit
 * buffer; parents accept or reject each complete PIN through onComplete.
 */
export function PinPad({ title, subtitle, error, onComplete, bottomLeft, disabled }: PinPadProps) {
  const colors = useThemeColors();
  const [digits, setDigits] = useState('');
  // Source of truth for fast taps, which can arrive before a re-render.
  const buffer = useRef('');
  const busy = useRef(false);
  const [shake] = useState(() => new Animated.Value(0));

  const update = (next: string) => {
    buffer.current = next;
    setDigits(next);
  };

  const reject = () => {
    Haptics.notificationAsync(Haptics.NotificationFeedbackType.Error).catch(() => {});
    Animated.sequence(
      [10, -10, 6, 0].map((toValue) => Animated.timing(shake, { toValue, duration: 50, useNativeDriver: true }))
    ).start();
  };

  const press = async (key: string) => {
    if (disabled || busy.current) return;
    Haptics.selectionAsync().catch(() => {});
    update(buffer.current + key);
    if (buffer.current.length < PIN_LENGTH) return;

    busy.current = true;
    let accepted = false;
    try {
      accepted = await onComplete(buffer.current);
    } catch {
      // Treated as a rejection: the pad must never stay frozen.
    }
    busy.current = false;
    update('');
    if (!accepted) reject();
  };

  const backspace = () => {
    if (disabled || busy.current) return;
    Haptics.selectionAsync().catch(() => {});
    update(buffer.current.slice(0, -1));
  };

  const keys = ['1', '2', '3', '4', '5', '6', '7', '8', '9'];

  return (
    <View className="items-center">
      <Text className="text-xl font-semibold text-gray-800 dark:text-gray-100 mb-1">{title}</Text>
      {subtitle ? (
        <Text className="text-sm text-gray-500 dark:text-gray-400 mb-6 text-center px-8">{subtitle}</Text>
      ) : (
        <View className="mb-6" />
      )}

      {/* Dots */}
      <Animated.View style={{ transform: [{ translateX: shake }] }}>
        <View className="flex-row gap-4 mb-3">
          {Array.from({ length: PIN_LENGTH }).map((_, i) => (
            <View
              key={i}
              className={`w-4 h-4 rounded-full border-2 ${
                i < digits.length
                  ? 'bg-blue-600 border-blue-600 dark:bg-blue-500 dark:border-blue-500'
                  : 'border-gray-400 dark:border-gray-600'
              }`}
            />
          ))}
        </View>
      </Animated.View>

      <Text className="text-sm text-red-500 mb-4 h-5">{error ?? ''}</Text>

      {/* Keypad */}
      <View className="flex-row flex-wrap justify-center" style={{ width: 260 }}>
        {keys.map((k) => (
          <TouchableOpacity
            key={k}
            onPress={() => press(k)}
            disabled={disabled}
            activeOpacity={0.6}
            className={`items-center justify-center m-2 rounded-full bg-gray-100 dark:bg-gray-800 ${disabled ? 'opacity-40' : ''}`}
            style={{ width: 68, height: 68 }}
          >
            <Text className="text-2xl font-medium text-gray-800 dark:text-gray-100">{k}</Text>
          </TouchableOpacity>
        ))}

        {/* Bottom row: optional action, 0, backspace */}
        <View className="items-center justify-center m-2" style={{ width: 68, height: 68 }}>
          {bottomLeft}
        </View>
        <TouchableOpacity
          onPress={() => press('0')}
          disabled={disabled}
          activeOpacity={0.6}
          className={`items-center justify-center m-2 rounded-full bg-gray-100 dark:bg-gray-800 ${disabled ? 'opacity-40' : ''}`}
          style={{ width: 68, height: 68 }}
        >
          <Text className="text-2xl font-medium text-gray-800 dark:text-gray-100">0</Text>
        </TouchableOpacity>
        <TouchableOpacity
          onPress={backspace}
          accessibilityLabel="Delete"
          disabled={disabled}
          activeOpacity={0.6}
          className="items-center justify-center m-2"
          style={{ width: 68, height: 68 }}
        >
          <Ionicons name="backspace-outline" size={26} color={colors.icon} />
        </TouchableOpacity>
      </View>
    </View>
  );
}
