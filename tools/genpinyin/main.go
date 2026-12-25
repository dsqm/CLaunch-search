// Command genpinyin 在打包阶段把拼音源表编译为运行程序使用的二进制索引。
package main

import (
	"flag"
	"fmt"
	"os"

	pinyintable "claunch-search/internal/pinyintable"
)

func main() {
	input := flag.String("input", "", "拼音源表路径")
	output := flag.String("output", "", "二进制索引输出路径")
	flag.Parse()

	if *input == "" || *output == "" {
		fmt.Fprintln(os.Stderr, "用法：genpinyin -input <pinyin.txt> -output <pinyin.bin>")
		os.Exit(2)
	}
	table, err := pinyintable.Compile(*input, *output)
	if err != nil {
		fmt.Fprintf(os.Stderr, "生成拼音索引失败：%v\n", err)
		os.Exit(1)
	}
	fmt.Printf("拼音索引已生成：%d 个汉字 -> %s\n", len(table), *output)
}
