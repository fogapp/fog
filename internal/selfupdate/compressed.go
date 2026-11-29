package selfupdate

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"strings"

	"github.com/klauspost/compress/zstd"

	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/supervise"
)

// A release carries each binary twice: as itself, and zstd-compressed
// beside it (about a third the size), named in the manifest as an artifact
// of its own under the binary's key plus CompressedSuffix — an entry of the
// same shape as every other, so install.sh, the Proxmox scripts and older
// fogds, which look keys up by name, never see it. The plain artifact's
// sha256 stays the binary's identity: the compressed file is checked
// against its own digest before it is decompressed, and what it
// decompresses to is kept only when it has the plain artifact's digest.
// Anything short of that falls back to the plain file.

// CompressedSuffix is what a compressed artifact adds to the binary's key
// in the manifest and to its file name.
const CompressedSuffix = ".zst"

// compressedWindow is the zstd window release artifacts are made with, and
// the most a downloaded one may ask a decoder to hold.
const compressedWindow = 8 << 20

// CompressArtifact writes src to dst as a release's compressed artifact
// (signtool zstd, from release.sh). One encoder goroutine at a fixed level
// and window: the same binary always compresses to the same bytes.
func CompressArtifact(dst io.Writer, src io.Reader) error {
	zw, err := zstd.NewWriter(dst,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(compressedWindow))
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, src); err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

// fetchArtifact stages the manifest's artifact key at dst, as
// downloadArtifact does, through its compressed twin when the manifest
// names one, and answers the binary's digest.
func (u *Updater) fetchArtifact(ctx context.Context, m *Manifest, key, dst string) (string, error) {
	art := m.Artifacts[key]
	if zart, ok := m.Artifacts[key+CompressedSuffix]; ok && zart.URL != "" {
		got, err := u.downloadCompressed(ctx, m, zart, art.SHA256, dst)
		if err == nil {
			return got, nil
		}
		os.Remove(dst)
		slog.Warn("selfupdate: the compressed artifact didn't install; fetching the plain one", "artifact", key, "err", err)
	}
	return u.downloadArtifact(ctx, m, art, dst)
}

// downloadCompressed stages the compressed artifact zart beside dst,
// checked against its own digest, then decompresses it into dst — bounded
// by maxBinaryBytes, fsynced — and answers the result's digest, which must
// be want, the plain artifact's. dst holds nothing unverified on return.
func (u *Updater) downloadCompressed(ctx context.Context, m *Manifest, zart ManifestArtifact, want, dst string) (string, error) {
	tmp := dst + CompressedSuffix
	defer os.Remove(tmp)
	if _, err := u.downloadArtifact(ctx, m, zart, tmp); err != nil {
		return "", err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return "", err
	}
	defer f.Close()
	zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(compressedWindow))
	if err != nil {
		return "", err
	}
	defer zr.Close()
	if err := supervise.Stage(zr, dst, maxBinaryBytes); err != nil {
		return "", fmt.Errorf("decompressing %s: %w", path.Base(zart.URL), err)
	}
	got, err := fsx.FileSHA256(dst)
	if err != nil {
		os.Remove(dst)
		return "", err
	}
	if want == "" || !strings.EqualFold(got, want) {
		os.Remove(dst)
		return "", fmt.Errorf("%s decompresses to %s, not the release's binary", path.Base(zart.URL), got)
	}
	return got, nil
}
