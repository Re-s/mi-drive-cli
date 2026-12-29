# Local SDK changes

Based on github.com/Guyuepp/xiaomi-drive-go v0.1.0; upstream license retained.
The root module uses a local Go module replacement, not edits to the Go cache.

Upload compatibility with the official web client:

- Below 4 GiB: 4 MiB blocks, no Merkle field.
- From 4 GiB to below 25 GiB: 8 MiB blocks.
- From 25 GiB: 16 MiB blocks.
- At least 4 GiB: include `merkleSha1` per block. Leaves are SHA-1 hashes of
  4 MiB slices. Parents hash concatenated raw child digests; an unpaired child
  is hashed alone. Depth is fixed by block size, including short final blocks.
- Streams are spooled before hashing so final size selects the correct format.

This implements existing integrity metadata, not encryption or E2EE.
Service/account-specific upload limits still apply.

Run SDK tests separately: `cd third_party/xiaomi-drive-go && go test ./...`.
