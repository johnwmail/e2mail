import React, { useState } from 'react';
import { AlertCircle, Loader2, Lock } from 'lucide-react';
import { authApi } from '../../api/auth';
import { useAuthStore } from '../../stores/useAuthStore';
import { useI18n } from '../../i18n';

export const LockScreen: React.FC = () => {
  const { t } = useI18n();
  const { session, unlock, logout } = useAuthStore();
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!password || loading) return;
    setLoading(true);
    setError(null);
    try {
      await authApi.verifyPassword(password);
      setPassword('');
      unlock();
    } catch (err: any) {
      setError(err?.message || t('lock.wrongPassword'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="min-h-[100dvh] w-full flex items-center justify-center bg-slate-950 p-4">
      <div className="w-full max-w-sm bg-slate-900 border border-slate-700 rounded-2xl shadow-2xl p-6 space-y-4">
        <div className="flex flex-col items-center text-center gap-2">
          <div className="w-12 h-12 rounded-2xl bg-blue-600 text-white flex items-center justify-center">
            <Lock className="w-6 h-6" />
          </div>
          <h1 className="text-base font-bold text-white">{t('lock.title')}</h1>
          <p className="text-xs text-slate-400">{t('lock.hint')}</p>
          {session?.email && (
            <p className="text-[11px] text-slate-500 truncate max-w-full">{session.email}</p>
          )}
        </div>

        {error && (
          <div role="alert" className="flex items-start gap-2 p-2.5 rounded-lg bg-red-950/50 border border-red-800/60 text-red-200 text-xs">
            <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
            <span className="break-words">{error}</span>
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-3">
          <input
            type="password"
            autoFocus
            required
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            aria-label={t('security.stepUpPassword')}
            placeholder={t('security.stepUpPassword')}
            className="w-full px-3 py-2.5 text-sm bg-slate-800 border border-slate-600 text-white rounded-xl outline-none focus:ring-2 focus:ring-blue-500 placeholder:text-slate-500"
          />
          <button
            type="submit"
            disabled={loading || !password}
            className="w-full py-2.5 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white rounded-xl text-sm font-semibold flex items-center justify-center gap-2 transition"
          >
            {loading && <Loader2 className="w-4 h-4 animate-spin" />}
            {loading ? t('lock.unlocking') : t('lock.unlock')}
          </button>
        </form>
        <button
          type="button"
          onClick={() => void logout()}
          className="w-full py-2 text-xs text-slate-400 hover:text-slate-200 transition"
        >
          {t('lock.logout')}
        </button>
      </div>
    </div>
  );
};
