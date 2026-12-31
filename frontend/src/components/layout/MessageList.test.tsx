import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MessageList } from './MessageList';
import { useAuthStore } from '../../stores/useAuthStore';
import { useMailStore } from '../../stores/useMailStore';
import { Account, MessageListResult, Session } from '../../types/api';

const mailMocks = vi.hoisted(() => ({
  getMessages: vi.fn(),
  getUnread: vi.fn(),
  getFolders: vi.fn(),
  setFlags: vi.fn(),
  deleteMessages: vi.fn(),
  moveMessages: vi.fn(),
}));

const contactMocks = vi.hoisted(() => ({
  resolve: vi.fn(),
  fetchAvatarBlob: vi.fn(),
}));

vi.mock('../../api/mail', () => ({ mailApi: mailMocks }));
vi.mock('../../api/addressBook', () => ({ contactsApi: contactMocks }));
vi.mock('../../api/pgp', () => ({
  pgpService: { clearKey: vi.fn(), fetchKeyringFromCloud: vi.fn(), getKey: vi.fn() },
}));

const account: Account = {
  id: 'acc-1',
  label: 'me@example.com',
  email: 'me@example.com',
  imapHost: 'mail.example.com',
  imapPort: 993,
  imapUseTls: true,
  imapAllowInsecureTls: false,
  smtpHost: 'mail.example.com',
  smtpPort: 587,
  smtpUseTls: true,
  smtpAllowInsecureTls: false,
  sieveHost: '',
  sievePort: 0,
  sieveUseTls: true,
  sieveAllowInsecureTls: false,
  username: 'me@example.com',
  isDefault: true,
  sortOrder: 0,
  createdAt: '',
  updatedAt: '',
};

const listResult: MessageListResult = {
  folder: 'INBOX',
  mode: 'messages',
  total: 2,
  page: 1,
  limit: 50,
  totalPages: 1,
  messages: [
    {
      uid: 101,
      messageId: '<first@example.com>',
      subject: 'First unread',
      date: new Date().toISOString(),
      from: [{ name: 'Alice', address: 'alice@example.com' }],
      to: [{ name: 'Me', address: 'me@example.com' }],
      flags: [],
      unread: true,
      starred: false,
      hasAttachment: false,
      size: 100,
      snippet: 'hello',
    },
    {
      uid: 102,
      messageId: '<second@example.com>',
      subject: 'Second read',
      date: new Date().toISOString(),
      from: [{ name: 'Bob', address: 'bob@example.com' }],
      to: [{ name: 'Me', address: 'me@example.com' }],
      flags: ['\\Seen'],
      unread: false,
      starred: false,
      hasAttachment: false,
      size: 100,
      snippet: 'world',
    },
  ],
};

function renderList() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MessageList />
    </QueryClientProvider>
  );
}

async function clickRow(text: string) {
  const row = (await screen.findByText(text)).closest('[data-uid]') as HTMLElement;
  fireEvent.pointerDown(row);
  fireEvent.pointerUp(row);
  fireEvent.click(row);
}

describe('MessageList unread handling', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({
      session: {
        id: 's1',
        email: 'me@example.com',
        username: 'me@example.com',
        accounts: [account],
        createdAt: '',
        lastActiveAt: '',
      } as Session,
      isAuthenticated: true,
      isLoading: false,
    });
    useMailStore.setState({
      currentFolder: 'INBOX',
      activeAccountId: 'acc-1',
      selectedUID: null,
      selectedFolder: null,
      searchQuery: '',
      searchInput: '',
      unreadView: false,
      page: 1,
      limit: 50,
      listMode: 'messages',
    });
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query.includes('min-width: 1024px'),
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as any;
    mailMocks.getMessages.mockResolvedValue(listResult);
    mailMocks.getUnread.mockResolvedValue({ ...listResult, messages: [] });
    mailMocks.getFolders.mockResolvedValue([]);
    mailMocks.setFlags.mockResolvedValue(undefined);
    contactMocks.resolve.mockResolvedValue({});
  });

  it('auto-selects the first unread message for preview without marking it read', async () => {
    renderList();
    await waitFor(() => expect(useMailStore.getState().selectedUID).toBe(101));
    expect(mailMocks.setFlags).not.toHaveBeenCalled();
  });

  it('marks an unread message as read only when the user explicitly clicks it', async () => {
    renderList();
    await waitFor(() => expect(useMailStore.getState().selectedUID).toBe(101));

    await clickRow('First unread');

    await waitFor(() =>
      expect(mailMocks.setFlags).toHaveBeenCalledWith(
        'INBOX',
        [101],
        ['\\Seen'],
        'add',
        'acc-1'
      )
    );
  });

  it('marks unread when activated via keyboard Enter', async () => {
    renderList();
    await waitFor(() => expect(useMailStore.getState().selectedUID).toBe(101));
    const row = (await screen.findByText('First unread')).closest('[data-uid]') as HTMLElement;
    row.focus();
    fireEvent.keyDown(row, { key: 'Enter' });
    await waitFor(() =>
      expect(mailMocks.setFlags).toHaveBeenCalledWith(
        'INBOX',
        [101],
        ['\\Seen'],
        'add',
        'acc-1'
      )
    );
  });

  it('thread mode: auto-select preview does not mark unread, clicking thread does', async () => {
    const olderRead = {
      ...listResult.messages[1],
      uid: 201,
      subject: 'Older read',
      date: new Date(Date.now() - 60_000).toISOString(),
      unread: false,
      flags: ['\\Seen'],
    };
    const newestUnread = {
      ...listResult.messages[0],
      uid: 202,
      subject: 'Newest unread',
      date: new Date().toISOString(),
      unread: true,
      flags: [],
    };
    mailMocks.getMessages.mockResolvedValue({
      ...listResult,
      mode: 'threads',
      messages: [],
      threads: [
        {
          threadId: 'thread-1',
          subject: 'Thread subject',
          date: newestUnread.date,
          senders: ['alice@example.com'],
          messageCount: 2,
          unreadCount: 1,
          starred: false,
          hasAttachment: false,
          messages: [olderRead, newestUnread],
        },
      ],
    });
    useMailStore.setState({ listMode: 'threads' });

    renderList();
    await waitFor(() => expect(useMailStore.getState().selectedUID).toBe(202));
    expect(mailMocks.setFlags).not.toHaveBeenCalled();

    fireEvent.click(await screen.findByText('Thread subject'));

    await waitFor(() =>
      expect(mailMocks.setFlags).toHaveBeenCalledWith(
        'INBOX',
        [202],
        ['\\Seen'],
        'add',
        'acc-1'
      )
    );
  });

  it('thread mode: clicking a thread marks all unread members read when newest is already read', async () => {
    const newestRead = {
      ...listResult.messages[1],
      uid: 302,
      messageId: '<newest@example.com>',
      subject: 'Re: Thread subject',
      date: new Date().toISOString(),
      unread: false,
      flags: ['\\Seen'],
    };
    const olderUnread = {
      ...listResult.messages[0],
      uid: 301,
      messageId: '<older@example.com>',
      subject: 'Thread subject',
      date: new Date(Date.now() - 60_000).toISOString(),
      unread: true,
      flags: [],
    };
    mailMocks.getMessages.mockResolvedValue({
      ...listResult,
      mode: 'threads',
      messages: [],
      threads: [
        {
          threadId: 'thread-2',
          subject: 'Thread subject',
          date: newestRead.date,
          senders: ['alice@example.com'],
          messageCount: 2,
          unreadCount: 1,
          starred: false,
          hasAttachment: false,
          messages: [newestRead, olderUnread],
        },
      ],
    });
    useMailStore.setState({ listMode: 'threads' });

    renderList();
    await waitFor(() => expect(useMailStore.getState().selectedUID).toBe(302));
    expect(mailMocks.setFlags).not.toHaveBeenCalled();

    fireEvent.click(await screen.findByText('Thread subject'));

    await waitFor(() =>
      expect(mailMocks.setFlags).toHaveBeenCalledWith(
        'INBOX',
        [301],
        ['\\Seen'],
        'add',
        'acc-1'
      )
    );
  });
});
