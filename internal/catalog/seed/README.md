# Catalog seed

The catalogs a release of fog ships with, one directory per catalog named
as in `DefaultRemotes` (`seed/fog-apps/`, `seed/fog-catalog/`). A fog reads
a catalog from here until its first fetch of that catalog succeeds, so a
machine with no route to the internet still has a store.

Nothing but this README is committed: `scripts/catalog-seed.sh` fills the
directory from checkouts of the catalog repositories, and
`scripts/release.sh` runs it before building.

The seed keeps each listing's logo and lead screenshot and drops the rest
(`internal/tools/catalogseed`), which keeps about 1.6 MB of pictures out of
the binary. A fog reading its seed shows every app with the picture its
card leads with; the full gallery arrives with the first fetch and is
served from the fog's own disk from then on, never from the internet.
