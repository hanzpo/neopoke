// Pictures Hanz sends from the apps. Kept in the workspace so a worker neo hands one
// to can open it by path, and served back to the apps for the chat history.
import { randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { sniffMime } from "../artifacts/service.ts";

export const MAX_IMAGES = 4;
export const MAX_IMAGE_BYTES = 10 * 1024 * 1024;

const EXT: Record<string, string> = { "image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp" };
const ID = /^[0-9a-f-]{36}\.(png|jpg|gif|webp)$/;

/** The bytes are not a picture the chat takes; the caller's fault, not the daemon's. */
export class BadImage extends Error {}

/** How a message to a task points at a picture: Claude and workers open the path themselves,
 *  and the apps turn the marker back into the picture. */
export const pictureMarker = (path: string) => `[Picture: ${path}]`;

const MARKER = /\[Picture: [^\]\n]*?([0-9a-f-]{36}\.(?:png|jpg|gif|webp))\]\n?/g;

/** A task message's text without its picture markers, and the ids of those pictures. */
export function splitPictures(text: string): { text: string; images: string[] } {
  const images = [...text.matchAll(MARKER)].map((m) => m[1]!);
  return images.length ? { text: text.replace(MARKER, "").trim(), images } : { text, images };
}

export interface ChatImage {
  /** file name in the media folder, also its id in history and URLs */
  id: string;
  mime: string;
  data: Buffer;
}

export class ChatMedia {
  readonly dir: string;

  constructor(workspace: string) {
    this.dir = join(workspace, "chat-media");
  }

  /** Raster images only, checked by their bytes: an SVG could carry script into the board. */
  save(data: Buffer, maxBytes = MAX_IMAGE_BYTES): ChatImage {
    if (!data.length) throw new BadImage("empty image");
    if (data.length > maxBytes) throw new BadImage(`image over ${maxBytes / 1024 / 1024} MB`);
    const mime = sniffMime(data);
    const ext = mime && EXT[mime];
    if (!ext) throw new BadImage("only PNG, JPEG, GIF and WebP images");
    mkdirSync(this.dir, { recursive: true, mode: 0o2770 });
    const id = `${randomUUID()}.${ext}`;
    writeFileSync(join(this.dir, id), data, { mode: 0o640 });
    return { id, mime: mime!, data };
  }

  read(id: string): { mime: string; data: Buffer } | undefined {
    if (!ID.test(id)) return undefined;
    try {
      const data = readFileSync(join(this.dir, id));
      return { mime: sniffMime(data) ?? "application/octet-stream", data };
    } catch {
      return undefined;
    }
  }

  /** Absolute, so a worker or a Claude task in another directory can open it too. */
  path(id: string): string {
    return join(this.dir, id);
  }
}
