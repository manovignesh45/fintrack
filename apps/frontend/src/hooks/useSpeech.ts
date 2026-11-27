import { useCallback, useEffect, useRef, useState } from 'react';

// Voice for the assistant, using what the browser ships: speech recognition for
// dictation and speech synthesis for reading replies aloud. Neither touches the
// FinTrack backend. Recognition exists in Chrome, Edge and Safari (where the
// browser sends the audio to its own speech service) and not in Firefox, so
// callers must check `supported` and hide the control otherwise.

// The Web Speech recognition API is not in TypeScript's DOM library under a
// stable name, so the small part used here is declared locally.
interface RecognitionAlternative {
  transcript: string;
}
interface RecognitionResult {
  readonly length: number;
  readonly isFinal: boolean;
  [index: number]: RecognitionAlternative;
}
interface RecognitionEvent {
  readonly results: { readonly length: number; [index: number]: RecognitionResult };
}
interface RecognitionErrorEvent {
  readonly error: string;
}
interface Recognition {
  lang: string;
  interimResults: boolean;
  continuous: boolean;
  onresult: ((event: RecognitionEvent) => void) | null;
  onerror: ((event: RecognitionErrorEvent) => void) | null;
  onend: (() => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
}
type RecognitionConstructor = new () => Recognition;

function recognitionConstructor(): RecognitionConstructor | undefined {
  if (typeof window === 'undefined') return undefined;
  const w = window as unknown as {
    SpeechRecognition?: RecognitionConstructor;
    webkitSpeechRecognition?: RecognitionConstructor;
  };
  return w.SpeechRecognition ?? w.webkitSpeechRecognition;
}

const RECOGNITION_ERRORS: Record<string, string> = {
  'not-allowed': 'Microphone access is blocked. Allow the microphone for this site in your browser settings.',
  'service-not-allowed': 'Microphone access is blocked. Allow the microphone for this site in your browser settings.',
  'audio-capture': 'No microphone was found.',
  'no-speech': "I didn't hear anything. Tap the mic and try again.",
  network: 'Voice input needs an internet connection.',
  'language-not-supported': 'This browser cannot recognise that language.',
};

/**
 * Dictation into a text field. `onTranscript` receives everything heard since
 * `start()`, growing as the person speaks, so the caller can show it live and
 * let them correct it before sending. Listening ends by itself at a pause.
 */
export function useDictation(lang: string, onTranscript: (text: string) => void) {
  const [listening, setListening] = useState(false);
  const [error, setError] = useState('');
  const recognitionRef = useRef<Recognition | null>(null);
  const onTranscriptRef = useRef(onTranscript);
  useEffect(() => {
    onTranscriptRef.current = onTranscript;
  }, [onTranscript]);

  const supported = recognitionConstructor() !== undefined;

  const stop = useCallback(() => {
    recognitionRef.current?.stop();
  }, []);

  const start = useCallback(() => {
    const Ctor = recognitionConstructor();
    if (!Ctor || recognitionRef.current) return;
    const recognition = new Ctor();
    recognition.lang = lang;
    recognition.interimResults = true;
    recognition.continuous = false;
    recognition.onresult = (event) => {
      let text = '';
      for (let i = 0; i < event.results.length; i++) {
        text += event.results[i][0].transcript;
      }
      onTranscriptRef.current(text.trim());
    };
    recognition.onerror = (event) => {
      // "aborted" is our own stop or a navigation away, not a failure to report.
      if (event.error !== 'aborted') {
        setError(RECOGNITION_ERRORS[event.error] ?? 'Voice input stopped unexpectedly. Try again.');
      }
    };
    recognition.onend = () => {
      recognitionRef.current = null;
      setListening(false);
    };
    setError('');
    try {
      recognition.start();
      recognitionRef.current = recognition;
      setListening(true);
    } catch {
      setError('Voice input could not start. Try again.');
    }
  }, [lang]);

  // Leaving the page releases the microphone.
  useEffect(
    () => () => {
      const recognition = recognitionRef.current;
      if (recognition) {
        recognition.onresult = null;
        recognition.onerror = null;
        recognition.onend = null;
        recognition.abort();
        recognitionRef.current = null;
      }
    },
    [],
  );

  return { supported, listening, error, start, stop };
}

/** Reads text aloud with the browser's built-in voice. */
export function useReadAloud(lang: string) {
  const supported = typeof window !== 'undefined' && 'speechSynthesis' in window && 'SpeechSynthesisUtterance' in window;

  const cancel = useCallback(() => {
    if (supported) window.speechSynthesis.cancel();
  }, [supported]);

  const speak = useCallback(
    (text: string) => {
      if (!supported || !text.trim()) return;
      window.speechSynthesis.cancel();
      const utterance = new SpeechSynthesisUtterance(text);
      utterance.lang = lang;
      window.speechSynthesis.speak(utterance);
    },
    [supported, lang],
  );

  // Do not keep talking after the page is left.
  useEffect(() => cancel, [cancel]);

  return { supported, speak, cancel };
}
