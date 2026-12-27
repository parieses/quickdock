package asr

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsnet/compress/bzip2"
)

func TestAssetsUseOfficialSourcesOnly(t *testing.T) {
	e := New(t.TempDir())
	for _, a := range e.assets() {
		for _, u := range a.urls {
			if strings.Contains(u, "gh-proxy.com") {
				t.Fatalf("asset %s hardcodes a third-party mirror: %s", a.rel, u)
			}
			if !strings.HasPrefix(u, "https://github.com/") && !strings.HasPrefix(u, "https://www.modelscope.cn/") {
				t.Fatalf("asset %s has unexpected source: %s", a.rel, u)
			}
		}
	}
}

func TestCleanText(t *testing.T) {
	got := CleanText("  <|zh|><|HAPPY|><|Speech|>你好，今天的天气不错。<|woitn|>  ")
	if got != "你好，今天的天气不错。" {
		t.Fatalf("CleanText = %q", got)
	}
}

func TestParseCLIText(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"json", "{\"text\": \"<|zh|>你好，世界。<|woitn|>\", \"timestamps\": [1,2]}\n", "你好，世界。"},
		{"legacy", "text: 今天 26 度\n", "今天 26 度"},
		{"multi", "{\"text\": \"第一句\"}\n{\"text\": \"第二句\"}\n", "第一句\n第二句"},
		{"empty", "onnxruntime loaded\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseCLIText(c.out)
			if c.want == "" {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, err %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestStatusAndDelete(t *testing.T) {
	dir := t.TempDir()
	e := New(dir)
	st := e.Status()
	if st.Ready || st.RuntimeReady || st.ModelReady || st.BaseDir != dir {
		t.Fatalf("unexpected fresh status: %+v", st)
	}
	for _, d := range []string{filepath.Join(e.RuntimeDir(), "bin"), e.ModelDir()} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{e.ExePath(), e.ModelPath(), e.TokensPath()} {
		if err := os.WriteFile(p, []byte("x"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	st = e.Status()
	if !st.Ready || !st.RuntimeReady || !st.ModelReady {
		t.Fatalf("expected ready status: %+v", st)
	}
	if err := e.DeleteModels(); err != nil {
		t.Fatal(err)
	}
	if !e.RuntimeReady() || e.ModelReady() {
		t.Fatal("DeleteModels should keep runtime only")
	}
	if err := e.DeleteAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("DeleteAll left dir: %v", err)
	}
}

// 回归：首次准备成功后压缩包已删，再次点「准备」不能去解压不存在的文件。
func TestPrepareRuntimeIdempotentWhenReady(t *testing.T) {
	e := New(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(e.ExePath()), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ExePath(), []byte("EXE"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := e.prepareRuntime(); err != nil {
		t.Fatalf("prepareRuntime on ready engine: %v", err)
	}
	if !e.RuntimeReady() {
		t.Fatal("runtime should stay ready")
	}
	if _, err := os.Stat(filepath.Join(e.baseDir, "runtime", runtimeArchive)); !os.IsNotExist(err) {
		t.Fatalf("archive should not be created when runtime is ready: %v", err)
	}
}

func TestExtractRuntimeBin(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "pkg.tar.bz2")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	bz, err := bzip2.NewWriter(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(bz)
	files := map[string]string{
		"sherpa-onnx-v2.0.3-win-x64-shared-MD-Release/bin/sherpa-onnx-offline.exe": "EXE",
		"sherpa-onnx-v2.0.3-win-x64-shared-MD-Release/lib/onnxruntime.dll":         "DLL",
		"sherpa-onnx-v2.0.3-win-x64-shared-MD-Release/include/foo.h":               "HEADER",
	}
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	e := New(filepath.Join(dir, "asr"))
	bin := filepath.Join(e.RuntimeDir(), "bin")
	if err := e.extractRuntimeBin(archive, bin); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sherpa-onnx-offline.exe", "onnxruntime.dll"} {
		got, err := os.ReadFile(filepath.Join(bin, want))
		if err != nil || len(got) == 0 {
			t.Fatalf("missing %s: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(bin, "foo.h")); !os.IsNotExist(err) {
		t.Fatal("include/ file should not be extracted")
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(archive, " ") {
		t.Fatal("unexpected space in archive path")
	}
}
