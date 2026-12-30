import { create } from 'zustand';
import { authApi } from '../api/auth';
import { webauthnApi } from '../api/2fa';
import { pgpService } from '../api/pgp';
import { clearAllDrafts } from '../utils/draftStorage';
import { LoginRequest, LoginResponse, Session } from '../types/api';

export interface LoginResult {
  requires2fa: true;
  challenge: string;
  methods?: string[];
}

interface AuthState {
  session: Session | null;
  isAuthenticated: boolean;
  isLoading: boolean;
  isLocked: boolean;
  login: (req: LoginRequest) => Promise<LoginResult | null>;
  verify2fa: (challenge: string, code: string) => Promise<void>;
  loginWithWebAuthn: (challenge: string, assertion: unknown) => Promise<void>;
  logout: () => Promise<void>;
  lock: () => void;
  unlock: () => void;
  initAuth: () => Promise<void>;
}

// Session 憑證只存在 HttpOnly cookie（由 backend 設定），前端唔再將 token／session
// 寫入 localStorage —— 避免 XSS 可以直接偷走可長期重用的 session ID。
export const useAuthStore = create<AuthState>((set) => {
  const applyLogin = (res: LoginResponse) => {
    set({
      session: res.session ?? null,
      isAuthenticated: true,
      isLoading: false,
      isLocked: false,
    });
  };

  return {
    session: null,
    isAuthenticated: false,
    isLoading: true,
    isLocked: false,

    login: async (req: LoginRequest) => {
      const res = await authApi.login(req);
      if (res.requires2fa) {
        return { requires2fa: true, challenge: res.challenge!, methods: res.methods };
      }
      applyLogin(res);
      return null;
    },

    verify2fa: async (challenge: string, code: string) => {
      const res = await authApi.verify2fa({ challenge, code });
      applyLogin(res);
    },

    loginWithWebAuthn: async (challenge: string, assertion: unknown) => {
      const res = await webauthnApi.loginVerify(challenge, assertion);
      applyLogin(res);
    },

    logout: async () => {
      try {
        await authApi.logout();
      } catch {
        // 忽略登出網路錯誤
      }
      // logout 同時清除 in-memory PGP key 同所有帳號草稿（唔留敏感內容俾下一位使用者）
      pgpService.clearKey();
      clearAllDrafts();
      set({
        session: null,
        isAuthenticated: false,
        isLoading: false,
        isLocked: false,
      });
    },

    lock: () => set({ isLocked: true }),
    unlock: () => set({ isLocked: false }),

    initAuth: async () => {
      // Cookie 會隨 same-origin request 自動送出；每次啟動向 server 確認會話。
      try {
        const session = await authApi.getMe();
        set({
          session,
          isAuthenticated: true,
          isLoading: false,
          isLocked: false,
        });
      } catch {
        set({
          session: null,
          isAuthenticated: false,
          isLoading: false,
          isLocked: false,
        });
      }
    },
  };
});
