// Types for the content API (internal/content/openapi.json) and the user API
// (internal/me). Hand-written: openapi-typescript doesn't support TypeScript 6
// yet. Keep them in step with the spec.

/** A pack in its primary edition: the pinned version, or else the latest. */
export type Pack = {
  pack: string; // undated: wikipedia_en_all_maxi
  version: string; // the primary edition: wikipedia_en_all_maxi_2026-08
  id: string;
  name: string;
  title: string;
  description?: string;
  language: string;
  flavour?: string;
  date: string;
  creator?: string;
  publisher?: string;
  tags?: string[];
  article_count: number;
  media_count: number;
  size_bytes: number;
  title_index: boolean;
};

export type Suggestion = {
  pack: string;
  title: string;
  path: string;
  redirect_from?: string;
  url: string;
};

export type SearchHit = {
  pack: string;
  title: string;
  path: string;
  snippet: string; // HTML with <b> only
  word_count: number;
  url: string;
};

export type SearchResults = {
  query: string;
  total: number;
  start: number;
  count: number;
  results: SearchHit[];
};

export type Heading = { id: string; title: string; level: number };

export type Article = {
  pack: string;
  version: string;
  path: string;
  redirected_from?: string;
  url: string;
  title: string;
  lead: string;
  toc: Heading[];
  html: string;
  source_url?: string;
  license?: { name: string; url?: string };
  attribution?: string;
};

export type ArticleRef = { pack: string; title: string; path: string; url: string };

export type Me = {
  id: number;
  email: string;
  name: string;
  is_admin: boolean;
  admin_fresh: boolean;
  history_paused: boolean;
  csrf_token: string;
};

export type Availability = 'current' | 'missing';

export type Bookmark = {
  id: number;
  pack: string;
  path: string;
  title: string;
  version: string;
  list: 'bookmarks' | 'reading';
  note: string;
  read_at: number | null;
  created_at: number;
  availability: Availability;
  url: string;
};

export type HistoryEntry = {
  id: number;
  pack: string;
  version: string;
  path: string;
  title: string;
  viewed_at: number;
  url: string;
};

export type Preferences = {
  theme: 'system' | 'light' | 'dark';
  font_size: number;
  width: 'narrow' | 'normal' | 'wide';
  default_pack: string;
};
