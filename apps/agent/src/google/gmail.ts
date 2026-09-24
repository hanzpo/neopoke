// Gmail: search, read, thread, draft. Read-only plus drafts by design: neo never sends.
import type { GoogleAuth } from "./auth.ts";

const BASE = "https://gmail.googleapis.com/gmail/v1/users/me";
const TZ = "America/Toronto";
const SEARCH_DETAIL_CONCURRENCY = 5;

export interface MessageSummary {
  id: string;
  threadId: string;
  date: string;
  from: string;
  to: string;
  subject: string;
  snippet: string;
  unread: boolean;
}
export interface MessageFull extends MessageSummary {
  cc: string;
  body: string;
  attachments: string[];
}

function header(headers: { name: string; value: string }[] | undefined, name: string): string {
  return headers?.find((h) => h.name.toLowerCase() === name.toLowerCase())?.value ?? "";
}

export function formatDate(internalDate: string | number | undefined): string {
  if (!internalDate) return "";
  return new Date(Number(internalDate)).toLocaleString("en-CA", { timeZone: TZ, dateStyle: "medium", timeStyle: "short" });
}

export function decodeEntities(s: string): string {
  return s
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&#x27;/g, "'")
    .replace(/&#(\d+);/g, (_, n) => String.fromCodePoint(Number(n)));
}

export function htmlToText(html: string): string {
  return html
    .replace(/<style[\s\S]*?<\/style>|<script[\s\S]*?<\/script>/gi, "")
    .replace(/<br\s*\/?>|<\/p>|<\/div>|<\/tr>|<\/li>|<\/h[1-6]>/gi, "\n")
    .replace(/<[^>]+>/g, "")
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/[ \t]+\n/g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

/** Walks a Gmail payload tree; prefers text/plain, falls back to stripped text/html. Collects attachment names. */
export function extractBody(payload: any): { body: string; attachments: string[] } {
  let plain = "",
    html = "";
  const attachments: string[] = [];
  const walk = (p: any) => {
    if (!p) return;
    const mime = String(p.mimeType ?? "");
    if (p.filename) attachments.push(p.filename);
    const data = p.body?.data ? Buffer.from(p.body.data, "base64url").toString("utf8") : "";
    if (mime === "text/plain" && data && !p.filename) plain += data;
    else if (mime === "text/html" && data && !p.filename) html += data;
    for (const c of p.parts ?? []) walk(c);
  };
  walk(payload);
  const body = plain.trim() || htmlToText(html);
  return { body: body.replace(/\r\n/g, "\n"), attachments };
}

export function summarize(m: any): MessageSummary {
  const h = m.payload?.headers;
  return {
    id: m.id,
    threadId: m.threadId,
    date: formatDate(m.internalDate),
    from: header(h, "From"),
    to: header(h, "To"),
    subject: header(h, "Subject"),
    snippet: decodeEntities(m.snippet ?? ""),
    unread: (m.labelIds ?? []).includes("UNREAD"),
  };
}

/** RFC 2822 message, base64url-encoded, as Gmail's drafts.create wants it. */
export function buildRaw(opts: {
  to: string;
  subject: string;
  body: string;
  cc?: string;
  inReplyTo?: string;
  references?: string;
}): string {
  const lines = [
    `To: ${opts.to}`,
    ...(opts.cc ? [`Cc: ${opts.cc}`] : []),
    `Subject: ${opts.subject.replace(/[\r\n]+/g, " ")}`,
    ...(opts.inReplyTo ? [`In-Reply-To: ${opts.inReplyTo}`, `References: ${(opts.references ?? opts.inReplyTo).trim()}`] : []),
    "MIME-Version: 1.0",
    "Content-Type: text/plain; charset=UTF-8",
    "Content-Transfer-Encoding: 8bit",
    "",
    opts.body,
  ];
  return Buffer.from(lines.join("\r\n"), "utf8").toString("base64url");
}

async function mapConcurrent<T, U>(values: T[], concurrency: number, fn: (value: T) => Promise<U>): Promise<U[]> {
  const results = new Array<U>(values.length);
  let next = 0;
  const worker = async () => {
    for (;;) {
      const index = next++;
      if (index >= values.length) return;
      results[index] = await fn(values[index]!);
    }
  };
  await Promise.all(Array.from({ length: Math.min(concurrency, values.length) }, worker));
  return results;
}

export class Gmail {
  private auth: GoogleAuth;
  constructor(auth: GoogleAuth) {
    this.auth = auth;
  }

  async search(q: string, max = 10): Promise<MessageSummary[]> {
    const n = Math.max(1, Math.min(25, max));
    const list = await this.auth.api(`${BASE}/messages?${new URLSearchParams({ q, maxResults: String(n) })}`);
    const ids: string[] = (list.messages ?? []).map((m: any) => m.id);
    const qs = "format=metadata&metadataHeaders=From&metadataHeaders=To&metadataHeaders=Subject&metadataHeaders=Date";
    // Gmail enforces a per-user concurrent request limit. A search can return 25
    // messages, so do not fan every metadata request out at once.
    const msgs = await mapConcurrent(ids, SEARCH_DETAIL_CONCURRENCY, (id) => this.auth.api(`${BASE}/messages/${id}?${qs}`));
    return msgs.map(summarize);
  }

  async read(id: string, maxChars = 12_000): Promise<MessageFull> {
    const m = await this.auth.api(`${BASE}/messages/${encodeURIComponent(id)}?format=full`);
    const { body, attachments } = extractBody(m.payload);
    return {
      ...summarize(m),
      cc: header(m.payload?.headers, "Cc"),
      body: body.length > maxChars ? body.slice(0, maxChars) + `\n…[truncated ${body.length - maxChars} chars]` : body,
      attachments,
    };
  }

  async thread(id: string, maxCharsPerMessage = 3000): Promise<MessageFull[]> {
    const t = await this.auth.api(`${BASE}/threads/${encodeURIComponent(id)}?format=full`);
    return (t.messages ?? []).map((m: any) => {
      const { body, attachments } = extractBody(m.payload);
      return {
        ...summarize(m),
        cc: header(m.payload?.headers, "Cc"),
        body: body.length > maxCharsPerMessage ? body.slice(0, maxCharsPerMessage) + "…" : body,
        attachments,
      };
    });
  }

  /** Creates a draft (never sends). When replying, threads it under the original message. */
  async draft(opts: {
    to: string;
    subject: string;
    body: string;
    cc?: string;
    replyToMessageId?: string;
  }): Promise<{ draftId: string; messageId: string; threadId: string; url: string }> {
    let inReplyTo: string | undefined,
      references: string | undefined,
      threadId: string | undefined,
      subject = opts.subject;
    if (opts.replyToMessageId) {
      const orig = await this.auth.api(
        `${BASE}/messages/${encodeURIComponent(opts.replyToMessageId)}?format=metadata&metadataHeaders=Message-ID&metadataHeaders=References&metadataHeaders=Subject`,
      );
      const h = orig.payload?.headers;
      inReplyTo = header(h, "Message-ID") || undefined;
      references = [header(h, "References"), inReplyTo].filter(Boolean).join(" ") || undefined;
      threadId = orig.threadId;
      const os = header(h, "Subject");
      if (!subject && os) subject = /^re:/i.test(os) ? os : `Re: ${os}`;
    }
    const raw = buildRaw({ to: opts.to, cc: opts.cc, subject, body: opts.body, inReplyTo, references });
    const d = await this.auth.api(`${BASE}/drafts`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ message: { raw, ...(threadId ? { threadId } : {}) } }),
    });
    return {
      draftId: d.id,
      messageId: d.message?.id,
      threadId: d.message?.threadId,
      url: `https://mail.google.com/mail/u/0/#drafts?compose=${d.message?.id}`,
    };
  }
}
