// <phaethon-desk>, for a page. Importing this module defines the element and
// gives TypeScript its shape. The script is the gateway's own
// (gateway/web/phaethon-desk.js), copied as it is when the package is built,
// so the element here and the one a gateway serves are the same file.
//
// It does nothing where there is no customElements, so a page rendered on a
// server first (Next, Remix, Astro) can import it at the top like any module.

import "./phaethon-desk.js";

/** Where the connection is. */
export type PhaethonDeskState = "connecting" | "live" | "error" | "closed";

export interface PhaethonDeskStateDetail {
  state: PhaethonDeskState;
  /** What went wrong, in words for a person. */
  error?: string;
  /** Whether the element will try again by itself. */
  retrying?: boolean;
  /** In how many milliseconds it will. */
  retryIn?: number;
  reconnecting?: boolean;
  attempt?: number;
  /** Why it is closed, when it never connected (no desk or token). */
  reason?: string;
  /** Once live: the desk's OS and screen size. */
  os?: string;
  width?: number;
  height?: number;
}

export interface PhaethonDeskFrameDetail {
  width: number;
  height: number;
  /** Frames drawn since the element connected. */
  count: number;
}

export interface PhaethonDeskTakeoverDetail {
  /** True when you have the desk and agents wait; false when it is handed back. */
  held: boolean;
}

export interface PhaethonDeskNoticeDetail {
  message: string;
  level: "info" | "error";
}

/** The element's events. They bubble and cross shadow roots. */
export interface PhaethonDeskEventMap {
  "phaethon-state": CustomEvent<PhaethonDeskStateDetail>;
  "phaethon-frame": CustomEvent<PhaethonDeskFrameDetail>;
  "phaethon-takeover": CustomEvent<PhaethonDeskTakeoverDetail>;
  "phaethon-notice": CustomEvent<PhaethonDeskNoticeDetail>;
}

type Listener<E> = (this: PhaethonDeskElement, ev: E) => unknown;

/** A <phaethon-desk>: its attributes as properties, and what it does. fps, quality and max-w are attributes only. */
export interface PhaethonDeskElement extends HTMLElement {
  /** The gateway: its URL, or a path on this page's origin (a proxy's prefix). Default: this page's origin. */
  src: string;
  /** host/id from desks(), or local/desktop. */
  desk: string;
  /** An embed token (bbe_...). A master token also works, for trusted pages on the same machine: the element trades it for an embed token. */
  token: string;
  /** Watch, do not touch. */
  viewOnly: boolean;
  /** Show the bar with the connection state and the take over button. */
  controls: boolean;
  readonly state: PhaethonDeskState;
  /** Whether this view has the desk. */
  readonly held: boolean;
  /** The desk's OS, once live. */
  readonly os: string;

  /** Resolves once the desk is yours: agents on it wait until you hand it back. */
  takeOver(): Promise<boolean>;
  handBack(): Promise<boolean>;
  focus(): void;
  /** The picture on the canvas now. */
  screenshot(type?: string, quality?: number): Promise<Blob>;

  addEventListener<K extends keyof PhaethonDeskEventMap>(type: K, listener: Listener<PhaethonDeskEventMap[K]>, options?: boolean | AddEventListenerOptions): void;
  addEventListener<K extends keyof HTMLElementEventMap>(type: K, listener: Listener<HTMLElementEventMap[K]>, options?: boolean | AddEventListenerOptions): void;
  addEventListener(type: string, listener: EventListenerOrEventListenerObject, options?: boolean | AddEventListenerOptions): void;
  removeEventListener<K extends keyof PhaethonDeskEventMap>(type: K, listener: Listener<PhaethonDeskEventMap[K]>, options?: boolean | EventListenerOptions): void;
  removeEventListener<K extends keyof HTMLElementEventMap>(type: K, listener: Listener<HTMLElementEventMap[K]>, options?: boolean | EventListenerOptions): void;
  removeEventListener(type: string, listener: EventListenerOrEventListenerObject, options?: boolean | EventListenerOptions): void;
}

/**
 * The element's own attributes, and its events as React 19 takes them on a
 * custom element (on + the event's name). For JSX, add it to your framework's
 * HTML attributes; the README shows React's.
 */
export interface PhaethonDeskAttributes {
  src?: string;
  desk?: string;
  token?: string;
  "view-only"?: boolean;
  controls?: boolean;
  fps?: number | string;
  quality?: number | string;
  "max-w"?: number | string;
  "onphaethon-state"?: (ev: PhaethonDeskEventMap["phaethon-state"]) => void;
  "onphaethon-frame"?: (ev: PhaethonDeskEventMap["phaethon-frame"]) => void;
  "onphaethon-takeover"?: (ev: PhaethonDeskEventMap["phaethon-takeover"]) => void;
  "onphaethon-notice"?: (ev: PhaethonDeskEventMap["phaethon-notice"]) => void;
}

declare global {
  interface HTMLElementTagNameMap {
    "phaethon-desk": PhaethonDeskElement;
  }
}
