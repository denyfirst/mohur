package store

import (
	"runtime"
	"testing"
)

// On Linux the room left on the disk is known, so a full disk is seen.
func TestTheFreeRoomIsKnownOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the room is known only on Linux, where Mohur runs")
	}
	if room, known := FreeSpace(t.TempDir()); !known || room == 0 {
		t.Fatalf("free room %d, known %v", room, known)
	}
	if _, known := FreeSpace("/no/such/folder"); known {
		t.Fatal("the room of a folder that does not exist is known")
	}
}
