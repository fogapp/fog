// Gzips the built UIs in place, the last step of `npm run build`: every
// compressible file under internal/ui/dist/app and internal/setupui/dist/app
// becomes name.gz and the original goes, so go:embed carries each once, in
// the form nearly every browser takes it. internal/spa serves the .gz bytes
// as they are to a client that accepts gzip and inflates them for one that
// does not. Fonts and images are compressed already and stay as they are.
//
// The output is the same for the same input: level 9, no file name, mtime
// 0, and the header's OS byte pinned (zlib writes the build host's), so a
// release build doesn't depend on which machine ran it.
import { gzipSync, constants } from "node:zlib";
import { readFileSync, readdirSync, unlinkSync, writeFileSync } from "node:fs";
import { extname, join } from "node:path";
import { fileURLToPath } from "node:url";

const COMPRESSIBLE = new Set([".js", ".mjs", ".css", ".html", ".svg", ".json", ".map", ".txt", ".ico", ".webmanifest"]);

const DISTS = ["../../internal/ui/dist/app", "../../internal/setupui/dist/app"].map((d) =>
  fileURLToPath(new URL(d, import.meta.url)),
);

function* files(dir) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name);
    if (e.isDirectory()) yield* files(p);
    else yield p;
  }
}

let before = 0;
let after = 0;
for (const dist of DISTS) {
  for (const f of files(dist)) {
    if (!COMPRESSIBLE.has(extname(f))) continue;
    const raw = readFileSync(f);
    const gz = gzipSync(raw, { level: constants.Z_BEST_COMPRESSION });
    gz[9] = 3; // OS: Unix, whatever the build host
    writeFileSync(f + ".gz", gz);
    unlinkSync(f);
    before += raw.length;
    after += gz.length;
  }
}
console.log(`precompress: ${(before / 1024).toFixed(0)} KiB of text -> ${(after / 1024).toFixed(0)} KiB gzipped`);
