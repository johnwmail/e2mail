// 草稿只按帳號分開儲存，登出時全部清除；唔再用單一全域 plaintext key。
const DRAFT_PREFIX = 'e2Mail_composer_draft:';
const LEGACY_DRAFT_KEY = 'e2Mail_composer_local';

export interface StoredDraft {
  to?: string;
  cc?: string;
  bcc?: string;
  subject?: string;
  body?: string;
}

const draftKey = (accountId?: string | null): string =>
  `${DRAFT_PREFIX}${encodeURIComponent(accountId || 'default')}`;

export function loadDraft(accountId?: string | null): StoredDraft | null {
  try {
    const raw = localStorage.getItem(draftKey(accountId));
    if (raw) return JSON.parse(raw) as StoredDraft;
    // 一次性遷移舊版全域草稿去當前帳號，之後唔再保留全域 key。
    const legacy = localStorage.getItem(LEGACY_DRAFT_KEY);
    if (!legacy) return null;
    const parsed = JSON.parse(legacy) as StoredDraft;
    localStorage.setItem(draftKey(accountId), JSON.stringify(parsed));
    localStorage.removeItem(LEGACY_DRAFT_KEY);
    return parsed;
  } catch {
    return null;
  }
}

export function saveDraft(accountId: string | null | undefined, draft: StoredDraft): void {
  try {
    localStorage.setItem(draftKey(accountId), JSON.stringify(draft));
  } catch {
    /* ignore storage errors (quota/private mode) */
  }
}

export function clearDraft(accountId?: string | null): void {
  try {
    localStorage.removeItem(draftKey(accountId));
  } catch {
    /* ignore */
  }
}

export function clearAllDrafts(): void {
  try {
    const keys: string[] = [];
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (key && (key.startsWith(DRAFT_PREFIX) || key === LEGACY_DRAFT_KEY)) {
        keys.push(key);
      }
    }
    for (const key of keys) localStorage.removeItem(key);
  } catch {
    /* ignore */
  }
}
