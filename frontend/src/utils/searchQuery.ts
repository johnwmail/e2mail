export type SearchScope =
  | 'all'
  | 'subject'
  | 'from'
  | 'to'
  | 'body'
  | 'unread'
  | 'read'
  | 'starred'
  | 'attachment';

export const SEARCH_SCOPES: SearchScope[] = [
  'all',
  'subject',
  'from',
  'to',
  'body',
  'unread',
  'read',
  'starred',
  'attachment',
];

const FILTER_SCOPES: Partial<Record<SearchScope, string>> = {
  unread: 'is:unread',
  read: 'is:read',
  starred: 'is:starred',
  attachment: 'has:attachment',
};

const quoteIfNeeded = (value: string): string => {
  if (!/\s/.test(value)) return value;
  if (/^".*"$/.test(value)) return value;
  return `"${value.replace(/"/g, '')}"`;
};

/** 將搜尋框文字同 operator scope 組合成 backend 接受嘅搜尋 query。 */
export function buildSearchQuery(input: string, scope: SearchScope): string {
  const raw = input.trim();
  switch (scope) {
    case 'subject':
    case 'from':
    case 'to':
    case 'body':
      return raw ? `${scope}:${quoteIfNeeded(raw)}` : '';
    case 'unread':
    case 'read':
    case 'starred':
    case 'attachment': {
      const filter = FILTER_SCOPES[scope]!;
      return raw ? `${raw} ${filter}` : filter;
    }
    default:
      return raw;
  }
}
