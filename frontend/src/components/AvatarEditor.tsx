// Making a profile picture: a photo, framed by dragging and zooming in a
// circle, or initials on a colour. Either way the browser draws a square
// PNG and fog re-draws it at 256px (internal/people/avatar.go), so what the
// circle shows here is what every app shows.

import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { ImageUp } from "lucide-react";
import Modal from "./Modal";
import Button from "./Button";
import Segmented from "./Segmented";
import { ErrorLine } from "./Async";
import { initials } from "./PersonAvatar";

// What the editor draws: 512px, so fog's 256 is a downscale.
const OUT = 512;
// The on-screen frame.
const VIEW = 240;
// Initials' backgrounds: one per hue family, dark enough for white text.
const COLOURS = ["#3b6ea8", "#2f7d6d", "#6b5ca5", "#a0526d", "#b0623a", "#7a6a3a", "#4a5568"];

type Mode = "photo" | "initials";

export default function AvatarEditor({ name, onSave, onClose }: {
  name: string;
  onSave: (png: Blob) => Promise<void>;
  onClose: () => void;
}) {
  const [mode, setMode] = useState<Mode>("photo");
  const [img, setImg] = useState<HTMLImageElement | null>(null);
  const [zoom, setZoom] = useState(1);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const [colour, setColour] = useState(COLOURS[0]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const file = useRef<HTMLInputElement>(null);
  const drag = useRef<{ x: number; y: number; ox: number; oy: number } | null>(null);
  const preview = useRef<HTMLCanvasElement>(null);

  // The photo covers the frame at zoom 1: its short side is the circle's
  // diameter. Panning never lets an edge into the circle.
  const base = img ? VIEW / Math.min(img.naturalWidth, img.naturalHeight) : 1;
  const w = img ? img.naturalWidth * base * zoom : 0;
  const h = img ? img.naturalHeight * base * zoom : 0;
  const clamp = (o: { x: number; y: number }, z = zoom) => ({
    x: Math.min(0, Math.max(VIEW - (img ? img.naturalWidth * base * z : 0), o.x)),
    y: Math.min(0, Math.max(VIEW - (img ? img.naturalHeight * base * z : 0), o.y)),
  });
  const pos = clamp(offset);

  function pick(f: File | undefined) {
    if (!f) return;
    setError(null);
    const url = URL.createObjectURL(f);
    const el = new Image();
    el.onload = () => {
      const s = VIEW / Math.min(el.naturalWidth, el.naturalHeight);
      setImg(el);
      setZoom(1);
      setOffset({ x: (VIEW - el.naturalWidth * s) / 2, y: (VIEW - el.naturalHeight * s) / 2 });
    };
    el.onerror = () => setError("That file isn't a picture this browser can open.");
    el.src = url;
  }

  // Zooming keeps the centre of the frame where it was.
  function rezoom(z: number) {
    if (!img) return;
    const c = VIEW / 2;
    const k = z / zoom;
    setOffset(clamp({ x: c - (c - pos.x) * k, y: c - (c - pos.y) * k }, z));
    setZoom(z);
  }

  function down(e: ReactPointerEvent) {
    if (!img) return;
    (e.target as Element).setPointerCapture(e.pointerId);
    drag.current = { x: e.clientX, y: e.clientY, ox: pos.x, oy: pos.y };
  }
  function move(e: ReactPointerEvent) {
    const d = drag.current;
    if (!d) return;
    setOffset(clamp({ x: d.ox + e.clientX - d.x, y: d.oy + e.clientY - d.y }));
  }

  function draw(canvas: HTMLCanvasElement, size: number) {
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    canvas.width = canvas.height = size;
    if (mode === "photo" && img) {
      const k = size / VIEW;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(img, pos.x * k, pos.y * k, w * k, h * k);
    } else {
      ctx.fillStyle = colour;
      ctx.fillRect(0, 0, size, size);
      ctx.fillStyle = "#ffffff";
      ctx.font = `600 ${size * 0.4}px "IBM Plex Sans", system-ui, sans-serif`;
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText(initials(name), size / 2, size / 2 + size * 0.02);
    }
  }

  // The initials preview is drawn the same way it will be saved.
  useEffect(() => {
    if (mode === "initials" && preview.current) draw(preview.current, VIEW);
  });

  async function save() {
    const canvas = document.createElement("canvas");
    draw(canvas, OUT);
    const blob = await new Promise<Blob | null>((r) => canvas.toBlob(r, "image/png"));
    if (!blob) {
      setError("This browser couldn't draw the picture.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onSave(blob);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't save the picture");
      setBusy(false);
    }
  }

  const ready = mode === "initials" || img !== null;
  return (
    <Modal title="Profile picture" onClose={onClose} width="max-w-sm">
      <div className="space-y-4">
        <div className="flex justify-center">
          <Segmented<Mode> label="Kind of picture" value={mode} onChange={setMode}
            options={[{ id: "photo", label: "Photo" }, { id: "initials", label: "Initials" }]} />
        </div>

        <div className="flex justify-center">
          <div className="relative overflow-hidden rounded-full border border-veil-edge bg-hover" style={{ width: VIEW, height: VIEW }}>
            {mode === "initials" ? (
              <canvas ref={preview} width={VIEW} height={VIEW} className="size-full" aria-label={`${initials(name)} on a coloured circle`} />
            ) : img ? (
              <img src={img.src} alt="" draggable={false}
                onPointerDown={down} onPointerMove={move} onPointerUp={() => (drag.current = null)}
                className="absolute max-w-none cursor-grab touch-none select-none active:cursor-grabbing"
                style={{ width: w, height: h, left: pos.x, top: pos.y }} />
            ) : (
              <button type="button" onClick={() => file.current?.click()}
                className="flex size-full flex-col items-center justify-center gap-2 text-sm text-ink-muted hover:text-ink">
                <ImageUp className="size-6" aria-hidden />
                Choose a photo
              </button>
            )}
          </div>
        </div>

        {mode === "photo" && img && (
          <div className="flex items-center gap-3">
            <label htmlFor="avatar-zoom" className="text-xs text-ink-muted">Zoom</label>
            <input id="avatar-zoom" type="range" min={1} max={4} step={0.01} value={zoom}
              onChange={(e) => rezoom(Number(e.target.value))} className="flex-1 accent-[var(--color-accent)]" />
            <Button variant="ghost" size="sm" onClick={() => file.current?.click()}>Another photo</Button>
          </div>
        )}
        {mode === "photo" && img && <p className="text-center text-hint text-ink-muted">Drag to frame your face.</p>}

        {mode === "initials" && (
          <div className="flex flex-wrap justify-center gap-2" role="radiogroup" aria-label="Colour">
            {COLOURS.map((c) => (
              <button key={c} type="button" role="radio" aria-checked={colour === c} aria-label={c}
                onClick={() => setColour(c)}
                className={`size-7 rounded-full ring-offset-2 ring-offset-fog-900 ${colour === c ? "ring-2 ring-accent" : ""}`}
                style={{ background: c }} />
            ))}
          </div>
        )}

        <input ref={file} type="file" accept="image/png,image/jpeg,image/gif,image/webp" className="hidden"
          onChange={(e) => { pick(e.target.files?.[0]); e.target.value = ""; }} />

        {error && <ErrorLine error={error} />}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={save} disabled={!ready || busy}>{busy ? "Saving…" : "Save picture"}</Button>
        </div>
      </div>
    </Modal>
  );
}
