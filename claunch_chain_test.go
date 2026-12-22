package main

import (
	"os"
	"path/filepath"
	"testing"
)

// chainTestIni 是按真实 CLaunchData/CLaunch.ini 结构（UTF-16 LE）构造的连锁
// 启动夹具：Page000 主页的 GitHub Desktop 连锁 Win 页的 Windows PowerShell
// （0ms）+ 常驻页的 traynard（900ms）；Page006 Win 页的重启资源管理器连锁
// 常驻页的开关触摸键盘（500ms）。页号/按钮号取自真实配置的节区序号
// （Chain000=0006000f → Page006[Btn015]，000a 即 10 → Page010）。开头保留
// [Pages] 节区，验证它不会干扰页号解析。
const chainTestIni = `[Pages]
Count=3
[Page000]
Name=主页
[Btn036]
Type=00000001
Name=GitHub Desktop
File=..\app\GitHubDesktop.exe
ChainBoot=2
Chain000=0006000f
Chain000Delay=0
Chain001=000a0008
Chain001Delay=900
[Page006]
Name=Win
[Btn008]
Type=00000001
Name=重启资源管理器
File=..\bat\重启资源管理器.bat
ChainBoot=1
Chain000=000a000a
Chain000Delay=500
[Btn015]
Type=00000006
Name=Windows PowerShell
File=14001f706806
[Page010]
Name=常驻
[Btn008]
Type=00000001
Name=traynard
File=..\traynard\traynard.exe
[Btn010]
Type=00000001
Name=开关触摸键盘
File=..\ImeSavior\ImeSavior.exe
`

// loadChainFixture 写盘并解析 chainTestIni，返回按名取按钮的便捷闭包。
func loadChainFixture(t *testing.T) func(name string) *Button {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(p, utf16leBytes(chainTestIni), 0644); err != nil {
		t.Fatal(err)
	}
	buttons, _, _, err := LoadCLaunch(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	return func(name string) *Button {
		for _, b := range buttons {
			if b.Name == name {
				return b
			}
		}
		t.Fatalf("找不到按钮 %q", name)
		return nil
	}
}

// TestLoadCLaunch_Chain 复刻真实配置的两个连锁场景：目标按「页号+页内按钮
// 号」的位置索引解析（hex 编码、跨页），延时逐条对应；无连锁按钮 Chain 为 nil。
func TestLoadCLaunch_Chain(t *testing.T) {
	get := loadChainFixture(t)

	ghd := get("GitHub Desktop")
	if ghd.ChainBoot != 2 {
		t.Errorf("ChainBoot=%d, want 2", ghd.ChainBoot)
	}
	if len(ghd.Chain) != 2 {
		t.Fatalf("len(Chain)=%d, want 2", len(ghd.Chain))
	}
	want := []struct {
		page, btn    int
		name, pageNm string
		delay        int
	}{
		{0x0006, 0x000f, "Windows PowerShell", "Win", 0},
		{0x000a, 0x0008, "traynard", "常驻", 900},
	}
	for i, w := range want {
		tg := ghd.Chain[i]
		if tg.PageIdx != w.page || tg.BtnIdx != w.btn {
			t.Errorf("Chain[%d] 引用=(%d,%d), want (%d,%d)", i, tg.PageIdx, tg.BtnIdx, w.page, w.btn)
		}
		if tg.Target == nil {
			t.Fatalf("Chain[%d].Target=nil, want %q", i, w.name)
		}
		if tg.Target.Name != w.name || tg.Target.Page != w.pageNm {
			t.Errorf("Chain[%d].Target=%q(%s), want %q(%s)", i, tg.Target.Name, tg.Target.Page, w.name, w.pageNm)
		}
		if tg.DelayMS != w.delay {
			t.Errorf("Chain[%d].DelayMS=%d, want %d", i, tg.DelayMS, w.delay)
		}
	}

	re := get("重启资源管理器")
	if len(re.Chain) != 1 {
		t.Fatalf("len(Chain)=%d, want 1", len(re.Chain))
	}
	tg := re.Chain[0]
	if tg.Target == nil || tg.Target.Name != "开关触摸键盘" || tg.Target.Page != "常驻" {
		t.Fatalf("连锁目标解析错误: %v", tg)
	}
	if tg.DelayMS != 500 {
		t.Errorf("DelayMS=%d, want 500", tg.DelayMS)
	}

	// 无 Chain 键的按钮（含被连锁的目标按钮）：Chain 保持 nil。
	for _, name := range []string{"traynard", "Windows PowerShell", "开关触摸键盘"} {
		if c := get(name).Chain; c != nil {
			t.Errorf("%s: Chain=%v, want nil", name, c)
		}
	}
}

// TestLoadCLaunch_ChainDangling 验证悬空引用与坏格式：目标定位不到时
// Target=nil（启动跳过、提示省略），PageIdx/BtnIdx 保留原值便于排查；
// 非 8 位 hex 的 ChainNNN 值按失效引用处理。
func TestLoadCLaunch_ChainDangling(t *testing.T) {
	ini := `[Page000]
Name=主页
[Btn000]
Type=00000001
Name=源头
File=..\app\a.exe
ChainBoot=2
Chain000=0006003f
Chain000Delay=100
Chain001=zzzzzzzz
Chain001Delay=200
`
	dir := t.TempDir()
	p := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(p, utf16leBytes(ini), 0644); err != nil {
		t.Fatal(err)
	}
	buttons, _, _, err := LoadCLaunch(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(buttons) != 1 {
		t.Fatalf("按钮数=%d, want 1", len(buttons))
	}
	b := buttons[0]
	if len(b.Chain) != 2 {
		t.Fatalf("len(Chain)=%d, want 2", len(b.Chain))
	}
	if b.Chain[0].PageIdx != 6 || b.Chain[0].BtnIdx != 0x3f || b.Chain[0].Target != nil {
		t.Errorf("Chain[0]=%+v, want 引用(6,0x3f) 且 Target=nil", b.Chain[0])
	}
	if b.Chain[1].DelayMS != 200 {
		t.Errorf("Chain[1].DelayMS=%d, want 200", b.Chain[1].DelayMS)
	}
	if b.Chain[1].Target != nil {
		t.Errorf("Chain[1].Target 非 nil，坏格式引用应保持失效")
	}
	if chainLaunchCount(b) != 0 {
		t.Errorf("chainLaunchCount=%d, want 0", chainLaunchCount(b))
	}
	if chainLaunchDesc(b) != "" {
		t.Errorf("chainLaunchDesc=%q, want 空（全部失效时省略）", chainLaunchDesc(b))
	}
}

// TestLoadCLaunch_ChainSubmenu 验证连锁目标可以是子菜单本体：页面级子菜单
// 按钮（Type 第 7 字符='1'）参与定位表，引用正常解析到它；启动层跳过交给
// chainTimeline（见下）。
func TestLoadCLaunch_ChainSubmenu(t *testing.T) {
	ini := `[Page000]
Name=主页
[Btn000]
Type=00000001
Name=源头
File=..\app\a.exe
Chain000=00000001
Chain000Delay=250
[Btn001]
Type=00000010
Name=工具箱
File=..\tools
`
	dir := t.TempDir()
	p := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(p, utf16leBytes(ini), 0644); err != nil {
		t.Fatal(err)
	}
	buttons, _, _, err := LoadCLaunch(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	var src *Button
	for _, b := range buttons {
		if b.Name == "源头" {
			src = b
		}
	}
	if src == nil || len(src.Chain) != 1 {
		t.Fatalf("连锁解析失败: %+v", src)
	}
	tg := src.Chain[0]
	if tg.Target == nil || !tg.Target.IsSubMenu || tg.Target.Name != "工具箱" {
		t.Fatalf("子菜单目标解析错误: %+v", tg)
	}
	if evs := chainTimeline(src); len(evs) != 1 {
		t.Errorf("chainTimeline 事件数=%d, want 1（子菜单本体被跳过）", len(evs))
	}
}

// TestChainTimeline 验证时间线模型：主按钮固定 0 时刻，目标按延时升序排列
// （负值先于主按钮——官方帮助明文），同延时保持列表顺序；悬空引用与
// 子菜单本体跳过。
func TestChainTimeline(t *testing.T) {
	main := &Button{Name: "主按钮"}
	neg := &Button{Name: "负延时项"}
	zero := &Button{Name: "零延时项"}
	late := &Button{Name: "晚延时项"}
	sub := &Button{Name: "子菜单", IsSubMenu: true}
	main.Chain = []ChainTarget{
		{PageIdx: -1, BtnIdx: -1, Target: late, DelayMS: 900}, // 列表乱序
		{PageIdx: -1, BtnIdx: -1, Target: neg, DelayMS: -500}, // 负值：先于主按钮
		{PageIdx: -1, BtnIdx: -1, Target: nil, DelayMS: 100},  // 悬空引用
		{PageIdx: -1, BtnIdx: -1, Target: zero, DelayMS: 0},   // 与主按钮同刻
		{PageIdx: -1, BtnIdx: -1, Target: sub, DelayMS: 300},  // 子菜单本体
	}
	evs := chainTimeline(main)
	want := []struct {
		delay  int
		target *Button
	}{
		{-500, neg},
		{0, nil}, // 主按钮
		{0, zero},
		{900, late},
	}
	if len(evs) != len(want) {
		t.Fatalf("事件数=%d, want %d: %+v", len(evs), len(want), evs)
	}
	for i, w := range want {
		if evs[i].DelayMS != w.delay || evs[i].Target != w.target {
			t.Errorf("events[%d]=(%d,%v), want (%d,%v)", i, evs[i].DelayMS, evs[i].Target, w.delay, w.target)
		}
	}
}

// TestChainDelayText 验证延时的展示文本：0 省略、负值「先于主按钮」、
// 正值一律以秒显示。
func TestChainDelayText(t *testing.T) {
	cases := map[int]string{
		0:    "",
		500:  "0.5s 后",
		900:  "0.9s 后",
		-500: "先于主按钮 500ms",
		1500: "1.5s 后",
	}
	for ms, want := range cases {
		if got := chainDelayText(ms); got != want {
			t.Errorf("chainDelayText(%d)=%q, want %q", ms, got, want)
		}
	}
}
