package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

const (
	colorReset  = "\033[0m"
	colorCyan   = "\033[36m"
	colorYellow = "\033[33m"
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
)

type Config struct {
	dir        string
	showLines  bool
	showSep    bool
	noColor    bool
	extensions []string
	maxSize    int64
	copyMode   bool
	outFile    string
}

type Stats struct {
	filesRead    int
	filesSkipped int
	linesTotal   int
}

func main() {
	dir := flag.String("dir", ".", "директория для обхода")
	showLines := flag.Bool("lines", false, "показывать номера строк (только в терминале)")
	noSep := flag.Bool("no-sep", false, "не показывать разделители между файлами")
	noColor := flag.Bool("no-color", false, "отключить цвета")
	ext := flag.String("ext", "", "фильтр расширений (например: .go,.txt,.md)")
	maxSizeMB := flag.Float64("max-size", 10, "максимальный размер файла в МБ")
	copyMode := flag.Bool("copy", false, "скопировать результат в буфер обмена")
	outFile := flag.String("out", "", "записать результат в файл")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Использование: filecat [опции]\n\n")
		fmt.Fprintf(os.Stderr, "Рекурсивно читает текстовые файлы и выводит их содержимое.\n\n")
		fmt.Fprintf(os.Stderr, "Опции:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nПримеры:\n")
		fmt.Fprintf(os.Stderr, "  filecat -dir ./src\n")
		fmt.Fprintf(os.Stderr, "  filecat -dir . -ext .go,.md -copy\n")
		fmt.Fprintf(os.Stderr, "  filecat -dir . -ext .go -out result.txt\n")
		fmt.Fprintf(os.Stderr, "  filecat -dir . -copy -out result.txt\n")
	}

	flag.Parse()

	var exts []string
	if *ext != "" {
		for _, e := range strings.Split(*ext, ",") {
			e = strings.TrimSpace(e)
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			exts = append(exts, strings.ToLower(e))
		}
	}

	isOutputMode := *copyMode || *outFile != ""
	cfg := Config{
		dir:        *dir,
		showLines:  *showLines && !isOutputMode,
		showSep:    !*noSep,
		noColor:    *noColor || isOutputMode,
		extensions: exts,
		maxSize:    int64(*maxSizeMB * 1024 * 1024),
		copyMode:   *copyMode,
		outFile:    *outFile,
	}

	info, err := os.Stat(cfg.dir)
	if err != nil {
		fatalf("не удалось открыть директорию: %v", err)
	}
	if !info.IsDir() {
		fatalf("'%s' не является директорией", cfg.dir)
	}

	stats := &Stats{}

	if isOutputMode {
		var buf bytes.Buffer
		if err := walkCollect(cfg, stats, &buf); err != nil {
			fatalf("ошибка обхода: %v", err)
		}
		result := buf.Bytes()

		if cfg.outFile != "" {
			if err := os.WriteFile(cfg.outFile, result, 0644); err != nil {
				fatalf("не удалось записать файл: %v", err)
			}
			fmt.Fprintf(os.Stderr, "%s✔ Записано в %s%s\n", colorGreen, cfg.outFile, colorReset)
		}

		if cfg.copyMode {
			if err := copyToClipboard(result); err != nil {
				fmt.Fprintf(os.Stderr, "%s✘ Буфер обмена недоступен: %v%s\n", colorRed, err, colorReset)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "%s✔ Скопировано в буфер обмена (%d байт)%s\n", colorGreen, len(result), colorReset)
		}
	} else {
		if err := walkPrint(cfg, stats); err != nil {
			fatalf("ошибка обхода: %v", err)
		}
	}

	printSummary(stats)
}

func walkCollect(cfg Config, stats *Stats, buf *bytes.Buffer) error {
	return filepath.WalkDir(cfg.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			warn("не удалось прочитать: %s (%v)", path, err)
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !matchExt(cfg.extensions, path) {
			return nil
		}
		if skip, sizeMB := overSize(d, cfg.maxSize); skip {
			warn("пропущен (слишком большой %.1f МБ): %s", sizeMB, path)
			stats.filesSkipped++
			return nil
		}
		lines, err := collectFile(path, buf)
		if err != nil {
			warn("пропущен (бинарный или ошибка чтения): %s", path)
			stats.filesSkipped++
			return nil
		}
		stats.filesRead++
		stats.linesTotal += lines
		return nil
	})
}

func walkPrint(cfg Config, stats *Stats) error {
	return filepath.WalkDir(cfg.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			warn("не удалось прочитать: %s (%v)", path, err)
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !matchExt(cfg.extensions, path) {
			return nil
		}
		if skip, sizeMB := overSize(d, cfg.maxSize); skip {
			warn("пропущен (слишком большой %.1f МБ): %s", sizeMB, path)
			stats.filesSkipped++
			return nil
		}
		lines, err := printFile(cfg, path)
		if err != nil {
			warn("пропущен (бинарный или ошибка чтения): %s", path)
			stats.filesSkipped++
			return nil
		}
		stats.filesRead++
		stats.linesTotal += lines
		return nil
	})
}

func collectFile(path string, buf *bytes.Buffer) (int, error) {
	content, lines, err := readText(path, false)
	if err != nil {
		return 0, err
	}
	sep := strings.Repeat("─", 60)
	fmt.Fprintf(buf, "\n%s\n  %s\n%s\n\n", sep, path, sep)
	buf.Write(content)
	buf.WriteByte('\n')
	return lines, nil
}

func printFile(cfg Config, path string) (int, error) {
	content, lines, err := readText(path, cfg.showLines)
	if err != nil {
		return 0, err
	}
	if cfg.showSep {
		sep := strings.Repeat("─", 60)
		if cfg.noColor {
			fmt.Printf("\n%s\n  %s\n%s\n\n", sep, path, sep)
		} else {
			fmt.Printf("\n%s%s%s\n  %s%s%s\n%s%s%s\n\n",
				colorCyan, sep, colorReset,
				colorYellow, path, colorReset,
				colorCyan, sep, colorReset)
		}
	}
	os.Stdout.Write(content)
	if cfg.showSep {
		fmt.Println()
	}
	return lines, nil
}

func readText(path string, showLines bool) ([]byte, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	probe := make([]byte, 512)
	n, _ := f.Read(probe)
	if !isText(probe[:n]) {
		return nil, 0, fmt.Errorf("бинарный")
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, 0, err
	}

	var out bytes.Buffer
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		if showLines {
			fmt.Fprintf(&out, "%6d  %s\n", lineNum, scanner.Text())
		} else {
			out.WriteString(scanner.Text())
			out.WriteByte('\n')
		}
	}
	return out.Bytes(), lineNum, scanner.Err()
}

func copyToClipboard(data []byte) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("clip")
	default:
		switch {
		case isAvailable("wl-copy"):
			cmd = exec.Command("wl-copy")
		case isAvailable("xclip"):
			cmd = exec.Command("xclip", "-selection", "clipboard")
		case isAvailable("xsel"):
			cmd = exec.Command("xsel", "--clipboard", "--input")
		default:
			return fmt.Errorf(
				"не найдено утилиты для буфера обмена\n" +
					"  X11/Wayland: sudo apt install xclip\n" +
					"  Wayland:     sudo apt install wl-clipboard")
		}
	}
	cmd.Stdin = bytes.NewReader(data)
	return cmd.Run()
}

func isAvailable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func matchExt(exts []string, path string) bool {
	if len(exts) == 0 {
		return true
	}
	e := strings.ToLower(filepath.Ext(path))
	for _, x := range exts {
		if x == e {
			return true
		}
	}
	return false
}

func overSize(d os.DirEntry, max int64) (bool, float64) {
	info, err := d.Info()
	if err != nil {
		return false, 0
	}
	if info.Size() > max {
		return true, float64(info.Size()) / 1024 / 1024
	}
	return false, 0
}

func isText(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return utf8.Valid(b)
}

func warn(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s[предупреждение]%s "+format+"\n", append([]any{colorRed, colorReset}, args...)...)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "Ошибка: "+format+"\n", args...)
	os.Exit(1)
}

func printSummary(stats *Stats) {
	fmt.Fprintf(os.Stderr, "%s\n📂 Прочитано файлов: %d | Строк: %d | Пропущено: %d%s\n",
		colorGreen, stats.filesRead, stats.linesTotal, stats.filesSkipped, colorReset)
}
