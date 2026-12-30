import { describe, it, expect, beforeEach } from 'vitest';
import { clearAllDrafts, clearDraft, loadDraft, saveDraft } from './draftStorage';

describe('draftStorage', () => {
  beforeEach(() => localStorage.clear());

  it('stores drafts separately per account and clears one account only', () => {
    saveDraft('acc-1', { to: 'alice@example.com', subject: 'one', body: 'hello', bcc: 'secret@example.com' });
    saveDraft('acc-2', { to: 'bob@example.com', subject: 'two', body: 'world' });

    expect(loadDraft('acc-1')).toEqual({ to: 'alice@example.com', subject: 'one', body: 'hello', bcc: 'secret@example.com' });
    expect(loadDraft('acc-2')?.subject).toBe('two');

    clearDraft('acc-1');
    expect(loadDraft('acc-1')).toBeNull();
    expect(loadDraft('acc-2')?.subject).toBe('two');
  });

  it('clears all account drafts and legacy key on logout', () => {
    localStorage.setItem('e2Mail_composer_local', JSON.stringify({ subject: 'legacy' }));
    saveDraft('acc-1', { subject: 'one' });
    saveDraft('acc-2', { subject: 'two' });

    clearAllDrafts();

    expect(localStorage.length).toBe(0);
    expect(loadDraft('acc-1')).toBeNull();
    expect(loadDraft('acc-2')).toBeNull();
  });

  it('migrates a legacy global draft to the current account and removes the legacy key', () => {
    localStorage.setItem('e2Mail_composer_local', JSON.stringify({ subject: 'old draft' }));

    expect(loadDraft('acc-1')).toEqual({ subject: 'old draft' });
    expect(localStorage.getItem('e2Mail_composer_local')).toBeNull();
    expect(loadDraft('acc-2')).toBeNull();
  });
});
