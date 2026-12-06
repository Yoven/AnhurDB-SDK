/**
 * AnhurDB TypeScript SDK — the wire shapes the L4 acervo adds (ADR-0048).
 *
 * One domain in one sentence: "where an acervo hit came from, what the L4 leg says about
 * itself, and what a tenant's subscription looks like". Mirrors server
 * `model.AcervoProvenance` / `model.AcervoLegMeta` (`server/model/acervo_search.go`) and
 * `handler.acervoSubscriptionView`; Go `AcervoProvenance`/`AcervoLegMeta`/`AcervoSubscription`
 * and Python `AcervoProvenance`/`AcervoLegMeta`/`AcervoSubscription` are the same shapes.
 *
 * @module
 */

/** Which acervo document a `public_library` hit was read from. */
export interface AcervoProvenance {
  /** The operator whose lake answered. */
  integrator: string;
  /** The partition the chunk belongs to. */
  especializacao: string;
  /** The lake version that answered, e.g. `"v000042"`. */
  acervo_version: string;
  /** Identifies the source document inside the lake. */
  doc_key: string;
  /** The document class (lei, jurisprudencia, ...). */
  tipo: string;
  /**
   * ADR-0049 page fields. The server omits each one (omitempty) when the hit is not a page, and
   * pages are 1-based, so an absent key (or 0 / false / "") means "no page". Open a page with
   * {@link MemoryAcervoApi.getAcervoPage}.
   */
  /** First page (1-based) of the source document this hit is on. */
  page_start?: number;
  /** Last page of the hit. */
  page_end?: number;
  /** The page can be opened with `getAcervoPage`. */
  has_page_image?: boolean;
  /** Neighbouring previous page of the same document (absent / 0 = none). */
  page_prev?: number;
  /** Neighbouring next page of the same document (absent / 0 = none). */
  page_next?: number;
  /** Title of the publication. */
  document_title?: string;
  /** Original file name. */
  document_filename?: string;
  /**
   * ADR-0049 §9 validity. Each is omitted by the server when absent. `source_url` is the
   * operator-supplied official URL: DATA to cite, never fetched by the SDK.
   */
  source_url?: string;
  /** First day the rule is in force (`YYYY-MM-DD`, UTC); absent = no lower bound. */
  valid_from?: string;
  /** Last day, inclusive (`YYYY-MM-DD`, UTC); absent = no upper bound. */
  valid_to?: string;
}

/** The page variants the server serves; `webp` is its default. */
export type AcervoPageVariant = "webp" | "thumb" | "text";

/**
 * One page read from the acervo: a WebP image for `webp`/`thumb`, UTF-8 text for `text`.
 */
export interface AcervoPage {
  /** The page bytes. */
  content: Uint8Array;
  /** The server's `Content-Type`, e.g. `"image/webp"` or `"text/plain; charset=utf-8"`. */
  contentType: string;
}

/**
 * The L4 leg's own report inside {@link RetrievalMeta.acervo}.
 *
 * Junior Tip [why not read `retrieval.degraded`/`reason` alone]: a consumer reads the
 * `embedding_*` reasons as "no passages". An L4 outage is never written into that meaning;
 * this block carries the leg's own facts.
 */
export interface AcervoLegMeta {
  /** True when the lake was searched. */
  ran: boolean;
  /** True when the leg could not answer fully (or at all). */
  degraded: boolean;
  /** Names why, when `degraded`. */
  reason?: string;
  /** The lake that answered (absent when none was opened). */
  integrator?: string;
  /** The acervo version that answered, e.g. `"v000042"`. */
  version?: string;
}

/**
 * `GET /api/v1/acervo/subscription`: the especializacoes the authenticated tenant may read.
 * A tenant with no subscription gets `integrator === ""` and two empty lists.
 */
export interface AcervoSubscription {
  /** The lake the tenant is subscribed to (`""` = none). */
  integrator: string;
  /** Searched when a request names no especializacao. */
  home: string[];
  /** Extra especializacoes a request may name. */
  consultable: string[];
}
