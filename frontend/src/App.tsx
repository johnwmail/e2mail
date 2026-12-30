import React, { useEffect, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useAuthStore } from './stores/useAuthStore';
import { useMailStore } from './stores/useMailStore';
import { useActiveAccount } from './hooks/useActiveAccount';
import { LoginForm } from './components/auth/LoginForm';
import { LockScreen } from './components/auth/LockScreen';
import { Header } from './components/layout/Header';
import { Sidebar } from './components/layout/Sidebar';
import { MessageList } from './components/layout/MessageList';
import { ViewerPane } from './components/layout/ViewerPane';
const Composer = React.lazy(() => import('./components/mail/Composer').then((m) => ({ default: m.Composer })));
const SettingsPage = React.lazy(() => import('./components/settings/SettingsPage').then((m) => ({ default: m.SettingsPage })));
const OnboardingWizard = React.lazy(() => import('./components/onboarding/OnboardingWizard').then((m) => ({ default: m.OnboardingWizard })));
import { Toast } from './components/ui/Toast';
import { connectEvents } from './api/sse';
import { pgpService } from './api/pgp';
import { refreshPgp } from './stores/usePgpStore';
import { onboardingApi, OnboardingStatus } from './api/onboarding';
import { applyDocumentLang, setLocale, t, useI18n } from './i18n';
import { useIdleLock } from './hooks/useIdleLock';

export const App: React.FC = () => {
  useI18n();
  const queryClient = useQueryClient();
  const { isAuthenticated, isLoading, isLocked, initAuth, logout, lock } = useAuthStore();
  const view = useMailStore((s) => s.view);
  const composerKey = useMailStore((s) => s.composerKey);
  const activeAccount = useActiveAccount();
  const [showOnboarding, setShowOnboarding] = useState(false);
  const theme = useMailStore((s) => s.theme);
  useIdleLock(isAuthenticated && !isLocked, lock);

  useEffect(() => {
    initAuth();

    const handleUnauthorized = () => {
      logout();
    };
    window.addEventListener('auth:unauthorized', handleUnauthorized);
    return () => window.removeEventListener('auth:unauthorized', handleUnauthorized);
  }, [initAuth, logout]);

  // 登入後檢查 onboarding 完成度（依 REQUIRE_2FA / REQUIRE_PGP）；未完成則只顯示 wizard
  const [onboardingStatus, setOnboardingStatus] = useState<OnboardingStatus | null>(null);
  const [onboardingChecked, setOnboardingChecked] = useState(false);
  useEffect(() => {
    if (!isAuthenticated) {
      setOnboardingStatus(null);
      setShowOnboarding(false);
      setOnboardingChecked(false);
      return;
    }
    let cancelled = false;
    (async () => {
      try {
        const st = await onboardingApi.status();
        if (cancelled) return;
        setOnboardingStatus(st);
        if (!st.completed) {
          setShowOnboarding(true);
        }
      } catch {
        // 檢查失敗唔阻塞 UI；backend gate 仍會保護 API。
      } finally {
        if (!cancelled) setOnboardingChecked(true);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [isAuthenticated]);

  // 登入後從 DB 載入 listMode（threads/messages），覆蓋本地快取，做到跨裝置一致
  const setListMode = useMailStore((s) => s.setListMode);
  useEffect(() => {
    if (!isAuthenticated || showOnboarding) return;
    import('./api/prefs')
      .then(async ({ prefsApi }) => {
        const [mode, savedTheme, savedLocale] = await Promise.all([
          prefsApi.get('listMode'),
          prefsApi.get('theme'),
          prefsApi.get('locale'),
        ]);
        if (mode === 'threads' || mode === 'messages') setListMode(mode);
        if (savedTheme === 'light' || savedTheme === 'dark' || savedTheme === 'system') {
          localStorage.setItem('e2Mail_theme', savedTheme);
          useMailStore.setState({ theme: savedTheme });
        }
        if (savedLocale === 'en' || savedLocale === 'zh-Hant') {
          setLocale(savedLocale);
          applyDocumentLang();
        }
      })
      .catch(() => {});
  }, [isAuthenticated, showOnboarding, setListMode]);

  // 套用外觀設定；system 模式會即時跟隨作業系統配色。
  useEffect(() => {
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const applyTheme = () => {
      document.documentElement.classList.toggle(
        'dark',
        theme === 'dark' || (theme === 'system' && media.matches)
      );
    };
    applyTheme();
    media.addEventListener('change', applyTheme);
    return () => media.removeEventListener('change', applyTheme);
  }, [theme]);

  // 登入後每次從雲端載入 PGP 金鑰包（唔留 localStorage；logout/session 過期後再 fetch）。
  // 鎖定時清走記憶體金鑰同 query cache，解鎖後重新由雲端載入。
  useEffect(() => {
    if (!isAuthenticated || showOnboarding) return;
    if (isLocked) {
      pgpService.clearKey();
      queryClient.clear();
      refreshPgp();
      return;
    }
    pgpService.fetchKeyringFromCloud().then((cloudKey) => {
      if (cloudKey) {
        console.log(t('app.pgpCloudSynced', { keyId: cloudKey.keyId }));
      }
      refreshPgp();
    });
  }, [isAuthenticated, isLocked, showOnboarding, queryClient]);

  // 訂閱 SSE 即時新信通知
  useEffect(() => {
    if (!isAuthenticated || isLocked || showOnboarding) return;

    const disconnect = connectEvents((event) => {
      console.log('[SSE Event]', event);
      if (event.type === 'NEW_MESSAGE' || event.type === 'FLAG_UPDATE' || event.type === 'EXPUNGE') {
        if (event.accountId) {
          queryClient.invalidateQueries({ queryKey: ['messages', event.accountId] });
          queryClient.invalidateQueries({ queryKey: ['folders', event.accountId] });
        } else {
          queryClient.invalidateQueries({ queryKey: ['messages'] });
          queryClient.invalidateQueries({ queryKey: ['folders'] });
        }
      }
    });

    return () => {
      disconnect();
    };
  }, [isAuthenticated, isLocked, showOnboarding, queryClient]);

  if (isLoading) {
    return (
      <div className="h-screen w-screen flex items-center justify-center bg-slate-900 text-white text-sm">
        {t('app.loading')}
      </div>
    );
  }

  if (!isAuthenticated) {
    return <LoginForm />;
  }
  if (!onboardingChecked) {
    return (
      <div className="h-screen w-screen flex items-center justify-center bg-slate-900 text-white text-sm">
        {t('app.loading')}
      </div>
    );
  }
  if (isLocked) {
    return <LockScreen />;
  }
  if (showOnboarding) {
    return (
      <div className="min-h-[100dvh] w-screen bg-slate-50 dark:bg-slate-950">
        <React.Suspense fallback={null}>
          <OnboardingWizard
            require2FA={onboardingStatus?.require2FA ?? true}
            requirePGP={onboardingStatus?.requirePGP ?? true}
            onComplete={() => {
              setShowOnboarding(false);
              refreshPgp();
            }}
          />
        </React.Suspense>
      </div>
    );
  }

  return (
    <div className="h-[100dvh] w-screen flex flex-col overflow-hidden bg-slate-50 dark:bg-slate-950">
      <Header />
      <div className="flex-1 flex overflow-hidden relative">
        {/* Sidebar 全域掛載：hamburger 喺任何頁（含 Settings）都開到手機 drawer。
            Settings 時隱藏桌面版側欄，保持原有全寬設定版面。 */}
        <Sidebar hideDesktop={view === 'settings'} />
        {view === 'settings' ? (
          <React.Suspense fallback={<div className="flex-1 flex items-center justify-center text-xs text-slate-500">{t('viewer.loading')}</div>}>
            <SettingsPage />
          </React.Suspense>
        ) : (
          <>
            <MessageList />
            <ViewerPane />
          </>
        )}
      </div>
      {view === 'mail' && activeAccount && (
        <React.Suspense fallback={null}>
          <Composer key={composerKey} />
        </React.Suspense>
      )}

      <Toast />
    </div>
  );
};
