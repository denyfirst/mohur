//go:build linux && (amd64 || arm64)

package store

// mmapAhead is how much of the database bbolt maps when it opens it. On
// 64-bit Linux, mapping past a file's end takes neither memory nor disk and
// grows nothing, so the database can reach 8 GiB before a write waits for
// a copy to finish.
const mmapAhead = 8 << 30
