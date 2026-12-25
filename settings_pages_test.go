package main

import (
	"regexp"
	"testing"
)

// TestAboutGitHubLinkMarkup 验证仅 GitHub 地址使用超链接标记，前置文字保持普通样式。
func TestAboutGitHubLinkMarkup(t *testing.T) {
	if aboutGitHubLabel != "GitHub：" {
		t.Errorf("前置文字=%q，期望 %q", aboutGitHubLabel, "GitHub：")
	}
	markup := aboutGitHubLinkMarkup()
	re := regexp.MustCompile(`^<a href="([^"]+)">([^<]+)</a>$`)
	m := re.FindStringSubmatch(markup)
	if m == nil {
		t.Fatalf("关于页链接标记格式错误：%q", markup)
	}
	const wantURL = "https://github.com/dsqm/CLaunch-search"
	if m[1] != wantURL {
		t.Errorf("跳转地址=%q，期望 %q", m[1], wantURL)
	}
	if m[2] != wantURL {
		t.Errorf("超链接文本=%q，期望 %q", m[2], wantURL)
	}
}

// TestIcons8AttributionMarkup 验证 Icons8 署名文字与可点击来源地址。
func TestIcons8AttributionMarkup(t *testing.T) {
	markup := icons8AttributionMarkup()
	want := `<a href="https://icons8.com">Icons by icons8.com</a>`
	if markup != want {
		t.Errorf("Icons8 署名标记=%q，期望 %q", markup, want)
	}
}

// TestAboutLicenseText 验证关于页显示的项目许可证标识。
func TestAboutLicenseText(t *testing.T) {
	if aboutLicenseText != "开源许可：GPL-3.0-or-later" {
		t.Errorf("关于页许可说明=%q", aboutLicenseText)
	}
}
