import { useEffect, useRef } from 'react';

/** 預設 15 分鐘無操作自動鎖定 */
export const DEFAULT_IDLE_LOCK_MS = 15 * 60 * 1000;

const ACTIVITY_EVENTS = ['mousemove', 'mousedown', 'keydown', 'wheel', 'touchstart', 'scroll'] as const;

export function useIdleLock(enabled: boolean, onLock: () => void): void {
  const onLockRef = useRef(onLock);
  onLockRef.current = onLock;

  useEffect(() => {
    if (!enabled) return;
    let lastActivity = Date.now();
    const markActivity = () => {
      lastActivity = Date.now();
    };
    for (const evt of ACTIVITY_EVENTS) {
      window.addEventListener(evt, markActivity, { passive: true });
    }
    const timer = window.setInterval(() => {
      if (Date.now() - lastActivity >= DEFAULT_IDLE_LOCK_MS) {
        lastActivity = Date.now();
        onLockRef.current();
      }
    }, 30_000);

    return () => {
      for (const evt of ACTIVITY_EVENTS) {
        window.removeEventListener(evt, markActivity);
      }
      window.clearInterval(timer);
    };
  }, [enabled]);
}
