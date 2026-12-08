package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeRuntimeZip(t *testing.T, payload []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(jsHostBinaryName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestRuntimeManagerInstallUpgradeAndRollback(t *testing.T) {
	assetName := fmt.Sprintf("koma-js-host-%s-%s.zip", runtime.GOOS, runtime.GOARCH)
	zip091, hash091 := makeRuntimeZip(t, []byte("FAKE-EXE-0.9.1"))
	zip092, hash092 := makeRuntimeZip(t, []byte("FAKE-EXE-0.9.2"))
	zip093, hash093 := makeRuntimeZip(t, []byte("FAKE-EXE-0.9.3-BROKEN"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0.9.1/koma-js-host-SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hash091, assetName)
		case "/v0.9.1/" + assetName:
			_, _ = w.Write(zip091)
		case "/v0.9.2/koma-js-host-SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hash092, assetName)
		case "/v0.9.2/" + assetName:
			_, _ = w.Write(zip092)
		case "/v0.9.3/koma-js-host-SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hash093, assetName)
		case "/v0.9.3/" + assetName:
			_, _ = w.Write(zip093)
		case "/v0.9.4/koma-js-host-SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), assetName)
		case "/v0.9.4/" + assetName:
			_, _ = w.Write(zip092)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rtRoot := filepath.Join(t.TempDir(), "runtimes")
	rm := NewRuntimeManager(RuntimeManagerOptions{
		SearchDirs:     []string{rtRoot},
		InstallRoot:    rtRoot,
		TargetVersion:  "0.9.1",
		ReleaseBaseURL: srv.URL,
		HTTPClient:     srv.Client(),
	})
	rm.selfTestFn = func(_ context.Context, exePath, wantVer string) error {
		b, err := os.ReadFile(exePath)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "BROKEN") {
			return errors.New("simulated self-test crash")
		}
		return nil
	}

	// 1. Initial install v0.9.1
	exe1, err := rm.InstallVersion(context.Background(), "0.9.1", nil)
	if err != nil {
		t.Fatalf("install 0.9.1: %v", err)
	}
	st := rm.Status()
	if !st.Installed || !st.Managed || st.Version != "0.9.1" || st.UpdateAvailable || st.ExecutablePath != exe1 {
		t.Fatalf("unexpected status after 0.9.1 install: %+v", st)
	}

	// 2. Koma upgrades to v0.9.2 -> UpdateAvailable becomes true, then install promotes 0.9.2 & keeps 0.9.1 as previous
	rm.SetTargetVersion("0.9.2")
	if !rm.Status().UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=true when target=0.9.2 > current=0.9.1")
	}
	exe2, err := rm.InstallVersion(context.Background(), "0.9.2", nil)
	if err != nil {
		t.Fatalf("upgrade to 0.9.2: %v", err)
	}
	if exe2 == exe1 {
		t.Fatalf("expected distinct versioned exe path on upgrade")
	}
	if st2 := rm.Status(); st2.Version != "0.9.2" || st2.UpdateAvailable {
		t.Fatalf("unexpected status after 0.9.2 upgrade: %+v", st2)
	}
	persisted := rm.readState(rtRoot)
	if persisted.Current != "0.9.2" || persisted.Previous != "0.9.1" {
		t.Fatalf("expected current=0.9.2 previous=0.9.1, got %+v", persisted)
	}

	// 3. Broken v0.9.3 fails --self-test -> quarantined in Bad, deleted from disk, stays on 0.9.2
	if _, err := rm.InstallVersion(context.Background(), "0.9.3", nil); err == nil {
		t.Fatalf("expected broken 0.9.3 self-test to fail")
	}
	if st3 := rm.Status(); st3.Version != "0.9.2" {
		t.Fatalf("expected rollback/stay on 0.9.2 after broken 0.9.3, got %+v", st3)
	}
	if _, err := rm.InstallVersion(context.Background(), "0.9.3", nil); err == nil || !strings.Contains(err.Error(), "已隔离") {
		t.Fatalf("expected quarantined version 0.9.3 to be skipped, got: %v", err)
	}

	// 4. Tampered SHA-256 v0.9.4 is rejected before extraction
	if _, err := rm.InstallVersion(context.Background(), "0.9.4", nil); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}

	// 5. Explicit SetAsideAndFallback on 0.9.2 rolls back cleanly to 0.9.1!
	fbExe, fbVer := rm.SetAsideAndFallback("0.9.2")
	if fbVer != "0.9.1" || fbExe != exe1 {
		t.Fatalf("expected fallback to 0.9.1 (%s), got ver=%q exe=%q", exe1, fbVer, fbExe)
	}
}
