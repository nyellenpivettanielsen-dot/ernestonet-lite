package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func testRenameApp(t *testing.T) *App {
	t.Helper()
	st := &Store{
		path: filepath.Join(t.TempDir(), "state.json"),
		S: State{Accounts: map[string]*Account{
			"cliente": {
				Username: "cliente",
				Devices: []Device{
					{ID: "device-a", MAC: "AA:BB:CC:00:00:01", Name: "Celular"},
					{ID: "device-b", MAC: "AA:BB:CC:00:00:02", Name: "Notebook"},
				},
			},
		}},
	}
	return &App{st: st}
}

func TestRenameDeviceChangesOnlySelectedMAC(t *testing.T) {
	a := testRenameApp(t)

	if err := a.renameDevice("cliente", "aa:bb:cc:00:00:02", "device-b", "Notebook trabalho"); err != nil {
		t.Fatalf("renameDevice() error = %v", err)
	}

	devices := a.st.S.Accounts["cliente"].Devices
	if got := devices[0].Name; got != "Celular" {
		t.Fatalf("other device name changed: got %q, want %q", got, "Celular")
	}
	if got := devices[1].Name; got != "Notebook trabalho" {
		t.Fatalf("selected device name = %q, want %q", got, "Notebook trabalho")
	}
}

func TestRenameDeviceRejectsMismatchedIDWithoutChangingNames(t *testing.T) {
	a := testRenameApp(t)

	err := a.renameDevice("cliente", "AA:BB:CC:00:00:02", "device-a", "Nome incorreto")
	if !errors.Is(err, errDeviceIdentityMismatch) {
		t.Fatalf("renameDevice() error = %v, want identity mismatch", err)
	}

	devices := a.st.S.Accounts["cliente"].Devices
	if devices[0].Name != "Celular" || devices[1].Name != "Notebook" {
		t.Fatalf("device names changed after rejected rename: %#v", devices)
	}
}

func TestRenameDeviceRejectsEmptyName(t *testing.T) {
	a := testRenameApp(t)
	if err := a.renameDevice("cliente", "AA:BB:CC:00:00:01", "device-a", "   "); err == nil {
		t.Fatal("renameDevice() accepted an empty name")
	}
}
