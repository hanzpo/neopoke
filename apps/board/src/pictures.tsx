import { ImageSquare, X } from "@phosphor-icons/react";
import { useEffect, useRef, useState } from "react";
import type { Api } from "./api.ts";
import { IconButton } from "./ui.tsx";

export const MAX_PICTURES = 4;
const MAX_BYTES = 10 * 1024 * 1024;
// Models downscale past this anyway; sending more only costs upload time.
const MAX_SIDE = 2048;
const KEEP_BYTES = 2 * 1024 * 1024;

/** A picture ready to send: the data URL the daemon takes, and a local URL to preview it. */
export interface Picture {
  data: string;
  preview: string;
}

/** Shrinks big photos and screenshots to MAX_SIDE. GIFs go as they are, to keep the animation. */
export async function prepare(file: File): Promise<Picture> {
  if (!file.type.startsWith("image/")) throw new Error(`${file.name} is not a picture`);
  let blob: Blob = file;
  if (file.type !== "image/gif") {
    let bmp: ImageBitmap;
    try {
      bmp = await createImageBitmap(file);
    } catch {
      throw new Error(`Can't read ${file.name || "that picture"}`);
    }
    const scale = Math.min(1, MAX_SIDE / Math.max(bmp.width, bmp.height));
    const plain = /^image\/(png|jpeg|webp)$/.test(file.type);
    if (scale < 1 || !plain || file.size > KEEP_BYTES) {
      const canvas = document.createElement("canvas");
      canvas.width = Math.round(bmp.width * scale);
      canvas.height = Math.round(bmp.height * scale);
      canvas.getContext("2d")!.drawImage(bmp, 0, 0, canvas.width, canvas.height);
      const encode = (type: string, q?: number) => new Promise<Blob | null>((r) => canvas.toBlob(r, type, q));
      // Screenshots stay sharp as PNG unless that is still heavy; photos go to JPEG.
      const png = file.type === "image/png" ? await encode("image/png") : null;
      blob = png && png.size <= KEEP_BYTES ? png : ((await encode("image/jpeg", 0.85)) ?? file);
    }
    bmp.close();
  }
  if (blob.size > MAX_BYTES) throw new Error(`${file.name || "That picture"} is over 10 MB`);
  const data = await new Promise<string>((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result));
    r.onerror = () => reject(new Error("Can't read that picture"));
    r.readAsDataURL(blob);
  });
  return { data, preview: URL.createObjectURL(blob) };
}

export const imageFiles = (list: FileList | null | undefined): File[] => [...(list ?? [])].filter((f) => f.type.startsWith("image/"));

// One fetch per picture for the page's lifetime; the bytes never change.
const cache = new Map<string, Promise<string>>();

/** A stored chat picture. The API needs the bearer token, so it can't be a plain <img src>. */
export function ChatPicture({ api, id, onOpen }: { api: Api; id: string; onOpen: (url: string) => void }) {
  const [url, setUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let live = true;
    let p = cache.get(id);
    if (!p) {
      p = api.media(id).then((b) => URL.createObjectURL(b));
      p.catch(() => cache.delete(id));
      cache.set(id, p);
    }
    p.then(
      (u) => live && setUrl(u),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, [api, id]);
  if (failed)
    return (
      <span className="pic pic-missing" title="Picture unavailable">
        <ImageSquare size={20} />
      </span>
    );
  if (!url) return <span className="pic pic-loading" aria-label="Loading picture" />;
  return (
    <button type="button" className="pic" onClick={() => onOpen(url)} aria-label="Open picture">
      <img src={url} alt="" />
    </button>
  );
}

export function Lightbox({ url, onClose }: { url: string; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const key = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    addEventListener("keydown", key);
    ref.current?.focus();
    return () => removeEventListener("keydown", key);
  }, [onClose]);
  return (
    <div className="lightbox" role="dialog" aria-modal="true" aria-label="Picture" tabIndex={-1} ref={ref} onClick={onClose}>
      <img src={url} alt="" onClick={(e) => e.stopPropagation()} />
      <IconButton label="Close (Esc)" className="lightbox-close" onClick={onClose}>
        <X size={20} />
      </IconButton>
    </div>
  );
}

/** The pictures waiting in the composer, each with a remove button. */
export function Tray({ pictures, onRemove }: { pictures: Picture[]; onRemove: (i: number) => void }) {
  return (
    <div className="pic-tray">
      {pictures.map((p, i) => (
        <span key={p.preview} className="pic-chip">
          <img src={p.preview} alt="" />
          <IconButton label="Remove picture" className="pic-remove" onClick={() => onRemove(i)}>
            <X size={12} weight="bold" />
          </IconButton>
        </span>
      ))}
    </div>
  );
}
