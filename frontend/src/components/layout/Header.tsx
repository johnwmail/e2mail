import React, { useEffect, useState } from 'react';
import { Mail, Search, LogOut, PenSquare, X, Menu, MessagesSquare, Lock, Check } from 'lucide-react';
import { useQueries } from '@tanstack/react-query';
import { useAuthStore } from '../../stores/useAuthStore';
import { useMailStore } from '../../stores/useMailStore';
import { useActiveAccount } from '../../hooks/useActiveAccount';
import { mailApi } from '../../api/mail';
import { FolderInfo } from '../../types/api';
import { folderDisplayName, useI18n } from '../../i18n';
import { buildSearchQuery, SearchScope } from '../../utils/searchQuery';

export const Header: React.FC = () => {
  const { t } = useI18n();
  const { session, logout, lock } = useAuthStore();
  const { searchQuery, searchInput, searchScope, setSearchQuery, setSearchInput, setSearchScope, clearSearch, openComposer, toggleSidebar, selectedUID, setSelectedUID, currentFolder, setCurrentFolder, setActiveAccountId, unreadView, setUnreadView, listMode, setListMode, setView } = useMailStore();
  const goHome = () => {
    clearSearch();
    setSelectedUID(null);
    setView('mail');
    setUnreadView(false);
    if (currentFolder !== 'INBOX') setCurrentFolder('INBOX');
  };
  const activeAccount = useActiveAccount();
  const [isMobileSearchOpen, setIsMobileSearchOpen] = useState(false);
  const [searchMenuOpen, setSearchMenuOpen] = useState(false);

  // 點擊未讀 badge → 切去該帳號嘅動態未讀虛擬列表（純 App 前端合併）
  const openUnread = () => {
    const acc = activeAccount || session?.accounts?.[0];
    if (!acc) return;
    setActiveAccountId(acc.id);
    setUnreadView(true);
  };

  const searchScopeOptions: { value: SearchScope; label: string; op: string }[] = [
    { value: 'all', label: t('header.searchScopeAll'), op: '' },
    { value: 'subject', label: t('header.searchScopeSubject'), op: 'subject:' },
    { value: 'from', label: t('header.searchScopeFrom'), op: 'from:' },
    { value: 'to', label: t('header.searchScopeTo'), op: 'to:' },
    { value: 'body', label: t('header.searchScopeBody'), op: 'body:' },
    { value: 'unread', label: t('header.searchScopeUnread'), op: 'is:unread' },
    { value: 'read', label: t('header.searchScopeRead'), op: 'is:read' },
    { value: 'starred', label: t('header.searchScopeStarred'), op: 'is:starred' },
    { value: 'attachment', label: t('header.searchScopeAttachment'), op: 'has:attachment' },
  ];
  const activeScopeOp = searchScopeOptions.find((o) => o.value === searchScope)?.op ?? '';
  const effectiveSearchQuery = buildSearchQuery(searchInput, searchScope);

  // Debounce：停低輸入 800ms 之後先 commit 落 searchQuery 觸發後台全文搜尋。
  // 每次打字都 reset，所以快速／連住打都只會 send 一次。Enter 仍可即時提交。
  useEffect(() => {
    if (effectiveSearchQuery === searchQuery) return;
    const t = setTimeout(() => setSearchQuery(effectiveSearchQuery), 800);
    return () => clearTimeout(t);
  }, [effectiveSearchQuery, searchQuery, setSearchQuery]);

  const handleScopeChange = (scope: SearchScope) => {
    setSearchScope(scope);
    // Operator 一改即刻用新 scope 搜尋，唔使等 debounce。
    setSearchQuery(buildSearchQuery(searchInput, scope));
    setSearchMenuOpen(false);
  };

  const renderOperatorMenu = () => (
    <div
      role="menu"
      aria-label={t('header.searchScope')}
      className="absolute left-0 right-0 top-full mt-1.5 z-50 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-700 rounded-xl shadow-lg p-1.5 max-h-72 overflow-y-auto text-left"
    >
      <p className="px-2 py-1 text-[11px] text-slate-500">{t('header.searchScope')}</p>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-0.5">
        {searchScopeOptions.map((opt) => (
          <button
            key={opt.value}
            type="button"
            role="menuitemradio"
            aria-checked={searchScope === opt.value}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => handleScopeChange(opt.value)}
            className={`flex items-center justify-between gap-2 px-2 py-2 min-h-10 rounded-lg text-xs text-left transition ${
              searchScope === opt.value
                ? 'bg-blue-50 dark:bg-blue-950/40 text-blue-700 dark:text-blue-300 font-semibold'
                : 'text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800'
            }`}
          >
            <span className="truncate">{opt.label}</span>
            {searchScope === opt.value && <Check className="w-3.5 h-3.5 shrink-0" />}
          </button>
        ))}
      </div>
    </div>
  );

  // 頂層合計：所有帳號嘅頂層 folder 未讀總和，不包括垃圾桶及 Virtual
  const accounts = session?.accounts ?? [];
  const foldersQueries = useQueries({
    queries: accounts.map((acc) => ({
      queryKey: ['folders', acc.id] as const,
      queryFn: () => mailApi.getFolders(acc.id),
      staleTime: 30000,
    })),
  });

  const totalUnread = foldersQueries.reduce((sum: number, q) => {
    if (!Array.isArray(q.data)) return sum;
    for (const f of q.data as FolderInfo[]) {
      const isTrash = f.specialUse === 'trash' || /trash|bin|垃圾/i.test(f.name);
      const isVirtual = /^virtual(\/|$)/i.test(f.name);
      const delim = f.delimiter || '/';
      const isTopLevel = !f.name.includes(delim);
      if (!isTopLevel || isTrash || isVirtual) continue;
      sum += f.unreadCount ?? 0;
    }
    return sum;
  }, 0);

  const handleSearchSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setSearchQuery(buildSearchQuery(searchInput, searchScope));
    setIsMobileSearchOpen(false);
  };

  const handleClearSearch = () => {
    clearSearch();
  };

  const getFolderDisplayName = (name: string) => folderDisplayName(name);

  return (
    <>
      <header
        className={`h-14 bg-white dark:bg-slate-900 border-b border-slate-200 dark:border-slate-800 px-3 md:px-4 flex items-center justify-between shrink-0 select-none z-30 relative safe-top ${
          selectedUID !== null ? 'hidden lg:flex' : 'flex'
        }`}
      >
        {/* 行動端全螢幕搜尋列 */}
        {isMobileSearchOpen ? (
          <div className="absolute inset-0 bg-white dark:bg-slate-900 px-3 flex items-center gap-2 z-40 safe-top">
            <form onSubmit={handleSearchSubmit} className="relative flex-1 min-w-0">
              <div className="flex items-center bg-slate-100 dark:bg-slate-800 rounded-lg focus-within:ring-2 focus-within:ring-blue-500">
                <Search className="w-4 h-4 text-slate-500 ml-3 shrink-0" />
                {searchScope !== 'all' && (
                  <button
                    type="button"
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => handleScopeChange('all')}
                    title={t('header.searchScope')}
                    className="ml-2 shrink-0 inline-flex items-center gap-1 max-w-[6.5rem] rounded-md bg-blue-100 dark:bg-blue-950/60 px-1.5 py-0.5 text-[10px] font-mono font-semibold text-blue-700 dark:text-blue-300"
                  >
                    <span className="truncate">{activeScopeOp}</span>
                    <X className="w-2.5 h-2.5 shrink-0" />
                  </button>
                )}
                <div className="relative flex-1 min-w-0">
                  <input
                    type="text"
                    autoFocus
                    value={searchInput}
                    onFocus={() => setSearchMenuOpen(true)}
                    onBlur={() => setSearchMenuOpen(false)}
                    onChange={(e) => {
                      setSearchInput(e.target.value);
                      setSearchMenuOpen(true);
                    }}
                    placeholder={t('header.searchPlaceholderMobile')}
                    className="w-full bg-transparent pl-2 pr-8 py-1.5 text-sm outline-none placeholder-slate-400"
                  />
                  {searchInput && (
                    <button
                      type="button"
                      onClick={handleClearSearch}
                      className="absolute right-2 top-1/2 -translate-y-1/2 text-slate-500 hover:text-slate-600"
                      aria-label={t('mailList.clearSearch')}
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>
              {searchMenuOpen && renderOperatorMenu()}
            </form>
            <button
              onClick={() => setIsMobileSearchOpen(false)}
              className="p-2 text-xs font-semibold text-slate-600 dark:text-slate-300"
            >
              {t('header.cancelSearch')}
            </button>
          </div>
        ) : (
          <>
            {/* 左側：漢堡選單 (Mobile) / Logo (Desktop) */}
            <div className="flex items-center gap-2.5">
              <div className="lg:hidden relative">
                <button
                  onClick={toggleSidebar}
                  className="p-2 -ml-1 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg transition"
                  title={t('header.openMenu')}
                  aria-label={t('header.openMenu')}
                >
                  <Menu className="w-5 h-5" />
                </button>
                {totalUnread > 0 && (
                  <button
                    onClick={openUnread}
                    className="absolute -top-0.5 -right-0.5 min-w-[16px] h-4 px-1 flex items-center justify-center rounded-full bg-red-600 text-white text-[9px] font-bold leading-none border-2 border-white dark:border-slate-900 hover:bg-red-700 transition"
                    title={t('header.viewUnread')}
                    aria-label={t('header.viewUnread')}
                  >
                    {totalUnread > 99 ? '99+' : totalUnread}
                  </button>
                )}
              </div>

              <button
                type="button"
                onClick={goHome}
                className="flex items-center gap-2 hover:opacity-80 active:opacity-60 transition text-left"
                title={t('header.goHome')}
                aria-label={t('header.goHome')}
              >
                <div className="w-8 h-8 rounded-lg bg-blue-600 flex items-center justify-center text-white shadow-sm shrink-0">
                  <Mail className="w-4 h-4" />
                </div>
                <div className="flex flex-col">
                  <span className="font-bold text-sm md:text-base text-slate-900 dark:text-white leading-tight">
                    e2Mail
                  </span>
                  <span className="lg:hidden text-xs text-slate-500 font-medium leading-none mt-0.5">
                    {unreadView ? t('header.unread') : getFolderDisplayName(currentFolder)}
                  </span>
                </div>
              </button>
            </div>

            {/* 中間搜尋欄 (Desktop 顯示) */}
            <div className="hidden md:flex flex-1 max-w-xl px-4 relative">
              <form onSubmit={handleSearchSubmit} className="relative w-full">
                <div className="flex items-center bg-slate-100 dark:bg-slate-800 rounded-lg focus-within:ring-2 focus-within:ring-blue-500">
                  <Search className="w-4 h-4 text-slate-500 ml-3 shrink-0" />
                  {searchScope !== 'all' && (
                    <button
                      type="button"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => handleScopeChange('all')}
                      title={t('header.searchScope')}
                      className="ml-2 shrink-0 inline-flex items-center gap-1 max-w-[8rem] rounded-md bg-blue-100 dark:bg-blue-950/60 px-1.5 py-0.5 text-[10px] font-mono font-semibold text-blue-700 dark:text-blue-300"
                    >
                      <span className="truncate">{activeScopeOp}</span>
                      <X className="w-2.5 h-2.5 shrink-0" />
                    </button>
                  )}
                  <div className="relative flex-1 min-w-0">
                    <input
                      type="text"
                      value={searchInput}
                      onFocus={() => setSearchMenuOpen(true)}
                      onBlur={() => setSearchMenuOpen(false)}
                      onChange={(e) => {
                        setSearchInput(e.target.value);
                        setSearchMenuOpen(true);
                      }}
                      placeholder={t('header.searchPlaceholder')}
                      className="w-full bg-transparent pl-2 pr-8 py-1.5 text-sm outline-none placeholder-slate-400"
                    />
                    {searchInput && (
                      <button
                        type="button"
                        onClick={handleClearSearch}
                        className="absolute right-2 top-1/2 -translate-y-1/2 text-slate-500 hover:text-slate-600"
                        aria-label={t('mailList.clearSearch')}
                      >
                        <X className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>
                {searchMenuOpen && renderOperatorMenu()}
              </form>
            </div>

            {/* 右側操作按鈕 */}
            <div className="flex items-center gap-1.5 md:gap-2.5">
              {/* 行動端搜尋觸發按鈕 */}
              <button
                onClick={() => setIsMobileSearchOpen(true)}
                className="md:hidden p-2 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg"
                title={t('common.search')}
                aria-label={t('common.search')}
              >
                <Search className="w-4 h-4" />
              </button>

              {/* Threads 模式 on/off（未讀虛擬列表唔支援對話串） */}
              {!unreadView && (
                <button
                  onClick={() => setListMode(listMode === 'threads' ? 'messages' : 'threads')}
                  className={`p-2 rounded-lg transition ${listMode === 'threads' ? 'bg-blue-600 text-white shadow-sm' : 'text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800'}`}
                  title={listMode === 'threads' ? t('header.messagesMode') : t('header.threadsMode')}
                  aria-label={listMode === 'threads' ? t('header.messagesMode') : t('header.threadsMode')}
                >
                  <MessagesSquare className="w-4 h-4" />
                </button>
              )}

              {/* 寫信按鈕 */}
              <button
                onClick={() => openComposer()}
                className="flex items-center gap-1 px-2.5 py-1.5 md:px-3 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-xs font-semibold transition shadow-sm"
                aria-label={t('common.compose')}
              >
                <PenSquare className="w-4 h-4 md:w-3.5 md:h-3.5" />
                <span className="hidden sm:inline">{t('common.compose')}</span>
              </button>

              <div className="hidden md:block h-4 w-px bg-slate-200 dark:bg-slate-700 mx-0.5" />

              {/* 使用者頭像 (Desktop 顯示) */}
              <div className="hidden md:flex items-center gap-1.5">
                <div className="w-7 h-7 rounded-full bg-indigo-100 text-indigo-700 flex items-center justify-center font-bold text-xs">
                  {session?.email?.[0]?.toUpperCase() || 'U'}
                </div>
                <span className="text-xs font-medium text-slate-700 dark:text-slate-300 max-w-[120px] truncate hidden xl:inline">
                  {session?.email}
                </span>
              </div>

              {/* 鎖定按鈕 (Desktop 顯示) */}
              <button
                onClick={lock}
                className="hidden md:block p-1.5 text-slate-500 hover:text-blue-600 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg transition"
                title={t('header.lock')}
                aria-label={t('header.lock')}
              >
                <Lock className="w-4 h-4" />
              </button>

              {/* 登出按鈕 (Desktop 顯示) */}
              <button
                onClick={logout}
                className="hidden md:block p-1.5 text-slate-500 hover:text-red-600 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg transition"
                title={t('common.logout')}
                aria-label={t('common.logout')}
              >
                <LogOut className="w-4 h-4" />
              </button>
            </div>
          </>
        )}
      </header>

    </>
  );
};
