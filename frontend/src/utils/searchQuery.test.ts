import { describe, it, expect } from 'vitest';
import { buildSearchQuery } from './searchQuery';

describe('buildSearchQuery', () => {
  it('keeps plain full-text query when scope is all', () => {
    expect(buildSearchQuery('Int', 'all')).toBe('Int');
    expect(buildSearchQuery('  Int  ', 'all')).toBe('Int');
    expect(buildSearchQuery('', 'all')).toBe('');
  });

  it('prefixes value scopes and quotes whitespace values', () => {
    expect(buildSearchQuery('Int', 'subject')).toBe('subject:Int');
    expect(buildSearchQuery('John WONG', 'from')).toBe('from:"John WONG"');
    expect(buildSearchQuery('a@b.com', 'to')).toBe('to:a@b.com');
    expect(buildSearchQuery('invoice', 'body')).toBe('body:invoice');
    expect(buildSearchQuery('', 'subject')).toBe('');
  });

  it('applies filter scopes with or without extra input', () => {
    expect(buildSearchQuery('', 'unread')).toBe('is:unread');
    expect(buildSearchQuery('Int', 'unread')).toBe('Int is:unread');
    expect(buildSearchQuery('', 'read')).toBe('is:read');
    expect(buildSearchQuery('bank', 'starred')).toBe('bank is:starred');
    expect(buildSearchQuery('', 'attachment')).toBe('has:attachment');
  });
});
