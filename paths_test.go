package main

import (
	"os"
	"path/filepath"
	"testing"
)

// firstExistingSub：Data 根下直接命中
func TestFirstExistingSub_DirectHit(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "Data")
	ini := filepath.Join(data, "CLaunch.ini")
	if err := os.MkdirAll(data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ini, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := firstExistingSub(filepath.Join(data, "CLaunch.ini")); got != ini {
		t.Fatalf("直接命中失败: got %q, want %q", got, ini)
	}
}

// firstExistingSub：Data 根下没有，在 Data\*\ 子文件夹命中
func TestFirstExistingSub_SubdirHit(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "Data")
	subIni := filepath.Join(data, "Sub", "CLaunch.ini")
	if err := os.MkdirAll(filepath.Dir(subIni), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subIni, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := firstExistingSub(filepath.Join(data, "CLaunch.ini")); got != subIni {
		t.Fatalf("子文件夹命中失败: got %q, want %q", got, subIni)
	}
}

// firstExistingSub：全部未命中，返回最后一个非空候选
func TestFirstExistingSub_Miss(t *testing.T) {
	dir := t.TempDir()
	cand := filepath.Join(dir, "Data", "CLaunch.ini")
	if got := firstExistingSub(cand); got != cand {
		t.Fatalf("未命中兜底失败: got %q, want %q", got, cand)
	}
}

// resolveCached：绝对路径原样返回，相对路径按 exe 目录解析
func TestResolveCached(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "Data", "CLaunch.ini")
	if got := resolveCached(abs); got != abs {
		t.Fatalf("绝对路径应原样返回: got %q, want %q", got, abs)
	}
	want := filepath.Join(exeDirOrDot(), "Data", "CLaunch.ini")
	if got := resolveCached(filepath.Join("Data", "CLaunch.ini")); got != want {
		t.Fatalf("相对路径解析失败: got %q, want %q", got, want)
	}
}

// storeRel：默认产出相对路径，且能被 resolveCached 还原
func TestStoreRel(t *testing.T) {
	abs := filepath.Join(exeDirOrDot(), "Data", "CLaunch.ini")
	rel := storeRel(abs)
	if filepath.IsAbs(rel) {
		t.Fatalf("应默认存相对路径: got %q", rel)
	}
	if got := resolveCached(rel); got != abs {
		t.Fatalf("相对路径往返不一致: got %q, want %q", got, abs)
	}
}
