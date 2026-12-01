package cuadriver

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestEmbeddedPackagingParity(t *testing.T) {
	for name, embedded := range map[string][]byte{"driver.json": driverJSON, "cua_tools.json": toolCatalogJSON} {
		path := filepath.Join("..", "..", "..", "packaging", "cua-driver", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, embedded) {
			t.Errorf("packaging and embedded %s differ", name)
		}
	}
	manifest := pinnedRelease()
	if manifest.Version != "0.34.0" || manifest.Tag != "cua-driver-rs-v0.34.0" || len(manifest.Targets) != 4 {
		t.Fatalf("wrong release pin: %+v", manifest)
	}
	for _, key := range []string{"darwin", "linux-x86_64", "linux-arm64", "windows-x86_64"} {
		target := manifest.Targets[key]
		want := []string{"cua-driver"}
		if key == "windows-x86_64" {
			want = []string{"cua-driver.exe", "cua-driver-uia.exe"}
		}
		if !slices.Equal(target.Files, want) || len(target.BinarySHA256) != len(want) {
			t.Fatalf("incomplete target %s: %+v", key, target)
		}
		for _, name := range target.Files {
			if len(target.BinarySHA256[name]) != 64 {
				t.Errorf("%s/%s has no SHA-256 pin", key, name)
			}
		}
	}
	var names []string
	for _, tool := range Catalog() {
		names = append(names, tool.Name)
	}
	want := []string{"list_apps", "list_windows", "get_window_state", "get_desktop_state", "zoom", "launch_app",
		"click", "double_click", "right_click", "drag", "scroll", "type_text", "press_key", "hotkey", "set_value", "invoke_menu"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("catalog names = %v", names)
	}
}
