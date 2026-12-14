//go:build !(linux && (amd64 || arm64))

package store

// mmapAhead is 0 where mapping ahead would grow the file to the map's size,
// as on Windows: the server runs on Linux.
const mmapAhead = 0
