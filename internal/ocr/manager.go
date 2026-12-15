package ocr

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Engine identifies which offline OCR backend Koma uses.
type Engine string

const (
	EngineSystem  Engine = "system"
	EnginePPOCRv6 Engine = "ppocrv6"

	detModelFile      = "PP-OCRv6_det_small.onnx"
	recModelFile      = "PP-OCRv6_rec_small.onnx"
	ortDLLFile        = "onnxruntime.dll"
	ortProvFile       = "onnxruntime_providers_shared.dll"
	ortDylibFile      = "libonnxruntime.dylib"
	ortDarwinProvFile = "libonnxruntime_providers_shared.dylib"
)

func ortRuntimeFile() string {
	if runtime.GOOS == "darwin" {
		return ortDylibFile
	}
	return ortDLLFile
}

func ortExtraFiles() []string {
	if runtime.GOOS == "darwin" {
		return []string{ortDylibFile, ortDarwinProvFile}
	}
	return []string{ortDLLFile, ortProvFile}
}

func NormalizeEngine(s string) Engine {
	if strings.EqualFold(strings.TrimSpace(s), string(EnginePPOCRv6)) {
		return EnginePPOCRv6
	}
	return EngineSystem
}

func (e Engine) DisplayName() string {
	if e == EnginePPOCRv6 {
		return "PP-OCRv6"
	}
	return "系统原生"
}

type modelAsset struct {
	Name, Label, URL, SHA256 string
	IsWhl                    bool
}

var ortWheelByPlatform = map[string]modelAsset{
	"windows/amd64": {
		Name:   "onnxruntime-1.32.0-win_amd64.whl",
		Label:  "推理引擎",
		URL:    "https://files.pythonhosted.org/packages/a9/3e/27039badc39a1b01628b6b40b1ff1bf4a886e6dfb2f311c483606b7c86f7/onnxruntime-1.32.0-cp312-cp312-win_amd64.whl",
		SHA256: "efe7456952c243a05a53d5b8732953625144642c2f3989094277f6217f0c0c40",
		IsWhl:  true,
	},
	"windows/arm64": {
		Name:   "onnxruntime-1.32.0-win_arm64.whl",
		Label:  "推理引擎",
		URL:    "https://files.pythonhosted.org/packages/5d/e1/2ee4e15cebe7c2868e1d9ef391450db0951e6bbb2f01b2eb926722e19397/onnxruntime-1.32.0-cp312-cp312-win_arm64.whl",
		SHA256: "64d394c69d561af3efd4d4f49dcac8f11d0ce135a20701c16d53b74056cd4cf8",
		IsWhl:  true,
	},
	"darwin/arm64": {
		Name:   "onnxruntime-1.32.0-macosx_14_0_arm64.whl",
		Label:  "推理引擎",
		URL:    "https://files.pythonhosted.org/packages/6f/a4/480cd367bc135dd9951c89d461cc6af6be9302cd2ce91e231f6cb0e7ee1b/onnxruntime-1.32.0-cp312-cp312-macosx_14_0_arm64.whl",
		SHA256: "d52510bbbcc880c13b826f7d75cdf33ac5cf0bb864d960000fc29ce73f0cb83e",
		IsWhl:  true,
	},
}

func ppocrAssets() ([]modelAsset, error) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return nil, errors.New("PP-OCRv6 本地引擎目前仅支持 Windows 与 macOS")
	}
	ort, ok := ortWheelByPlatform[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return nil, fmt.Errorf("当前架构（%s/%s）暂不支持自动下载 PP-OCRv6 推理引擎，请使用系统原生文字识别", runtime.GOOS, runtime.GOARCH)
	}
	return []modelAsset{
		{
			Name:   detModelFile,
			Label:  "检测模型",
			URL:    "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/onnx/PP-OCRv6/det/PP-OCRv6_det_small.onnx",
			SHA256: "090f04abcd9d9a7498bc4ebf677e4cb9bdce1fe4197ddb7e529f1ef44e1ff94f",
		},
		{
			Name:   recModelFile,
			Label:  "识别模型",
			URL:    "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/onnx/PP-OCRv6/rec/PP-OCRv6_rec_small.onnx",
			SHA256: "6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884",
		},
		ort,
	}, nil
}

// DownloadProgress reports live progress while fetching PP-OCRv6 models and runtime.
type DownloadProgress struct {
	Stage                string
	Percent              float64
	ItemIndex, ItemTotal int
	Downloaded, Total    int64
}

func Installed(dir string) bool {
	if dir == "" {
		return false
	}
	for _, f := range []string{detModelFile, recModelFile, ortRuntimeFile()} {
		if info, err := os.Stat(filepath.Join(dir, f)); err != nil || info.IsDir() || info.Size() < 1024 {
			return false
		}
	}
	return true
}

func DiskUsageBytes(dir string) int64 {
	if dir == "" {
		return 0
	}
	var total int64
	files := append([]string{detModelFile, recModelFile}, ortExtraFiles()...)
	for _, f := range files {
		if info, err := os.Stat(filepath.Join(dir, f)); err == nil && !info.IsDir() {
			total += info.Size()
		}
	}
	return total
}

func Uninstall(dir string) error {
	if dir == "" {
		return nil
	}
	var firstErr error
	files := append([]string{detModelFile, recModelFile}, ortExtraFiles()...)
	for _, f := range files {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DownloadPPOCRv6 fetches, SHA256-verifies, and atomically installs PP-OCRv6 models & ORT DLLs.
func DownloadPPOCRv6(ctx context.Context, dir string, onProgress func(DownloadProgress)) error {
	if dir == "" {
		return errors.New("未配置模型存储目录")
	}
	assets, err := ppocrAssets()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败：%w", err)
	}
	client := &http.Client{
		Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 20 * time.Second},
	}
	totalItems := len(assets)
	report := func(stage string, pct float64, idx int, done, total int64) {
		if onProgress != nil {
			onProgress(DownloadProgress{Stage: stage, Percent: pct, ItemIndex: idx, ItemTotal: totalItems, Downloaded: done, Total: total})
		}
	}

	for i, a := range assets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if (!a.IsWhl && verifyFileSHA256(filepath.Join(dir, a.Name), a.SHA256)) ||
			(a.IsWhl && fileSize(filepath.Join(dir, ortRuntimeFile())) > 1024*1024) {
			report("下载"+a.Label, float64(i+1)*100/float64(totalItems), i+1, 0, 0)
			continue
		}

		tmpFile := filepath.Join(dir, a.Name+".downloading")
		_ = os.Remove(tmpFile)
		err := downloadAndVerify(ctx, client, a.URL, tmpFile, a.SHA256, func(done, total int64) {
			frac := 0.0
			if total > 0 {
				frac = min(1.0, float64(done)/float64(total))
			}
			report("下载"+a.Label, (float64(i)+frac)*100/float64(totalItems), i+1, done, total)
		})
		if err != nil {
			_ = os.Remove(tmpFile)
			if errors.Is(err, context.Canceled) {
				return errors.New("已取消下载")
			}
			return fmt.Errorf("下载%s失败：%w", a.Label, err)
		}
		if a.IsWhl {
			err = extractORTDLLs(tmpFile, dir)
			_ = os.Remove(tmpFile)
			if err != nil {
				return fmt.Errorf("解压推理引擎失败：%w", err)
			}
		} else if err := atomicRename(tmpFile, filepath.Join(dir, a.Name)); err != nil {
			return fmt.Errorf("写入 %s 失败：%w", a.Name, err)
		}
	}
	report("安装完成", 100, totalItems, 0, 0)
	return nil
}

type progressWriter struct {
	ctx   context.Context
	total int64
	done  int64
	last  time.Time
	fn    func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	p.done += int64(len(b))
	if p.fn != nil && time.Since(p.last) >= 80*time.Millisecond {
		p.fn(p.done, p.total)
		p.last = time.Now()
	}
	return len(b), nil
}

func downloadAndVerify(ctx context.Context, client *http.Client, url, tmpPath, expectedSHA256 string, onBytes func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Koma-OCR-Downloader/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	h := sha256.New()
	pw := &progressWriter{ctx: ctx, total: resp.ContentLength, last: time.Now(), fn: onBytes}
	_, copyErr := io.CopyBuffer(io.MultiWriter(f, h, pw), resp.Body, make([]byte, 64*1024))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if onBytes != nil {
		onBytes(pw.done, resp.ContentLength)
	}
	if got := hex.EncodeToString(h.Sum(nil)); expectedSHA256 != "" && !strings.EqualFold(got, expectedSHA256) {
		return fmt.Errorf("SHA256 校验失败（期望 %s，实际 %s）", expectedSHA256[:12], got[:12])
	}
	return nil
}

func verifyFileSHA256(path, expected string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expected)
}

func fileSize(path string) int64 {
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}

func atomicRename(tmp, dst string) error {
	_ = os.Remove(dst)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func extractORTDLLs(whlPath, destDir string) error {
	zr, err := zip.OpenReader(whlPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if runtime.GOOS == "darwin" {
		foundMain := false
		for _, zf := range zr.File {
			if zf.Mode()&os.ModeSymlink != 0 || zf.UncompressedSize64 < 1024 {
				continue
			}
			base := filepath.Base(zf.Name)
			if !strings.HasPrefix(zf.Name, "onnxruntime/capi/") || !strings.HasSuffix(base, ".dylib") {
				continue
			}
			var target string
			switch {
			case base == ortDarwinProvFile:
				target = ortDarwinProvFile
			case strings.HasPrefix(base, "libonnxruntime.") && !strings.Contains(base, "providers"):
				target = ortDylibFile
			default:
				continue
			}
			if err := extractZipEntry(zf, filepath.Join(destDir, target)); err != nil {
				return err
			}
			if target == ortDylibFile {
				foundMain = true
			}
		}
		if !foundMain {
			return errors.New("安装包中未找到 libonnxruntime.dylib")
		}
		return nil
	}

	want := map[string]string{
		"onnxruntime/capi/onnxruntime.dll":                  ortDLLFile,
		"onnxruntime/capi/onnxruntime_providers_shared.dll": ortProvFile,
	}
	foundMain := false
	for _, zf := range zr.File {
		target, ok := want[zf.Name]
		if !ok {
			continue
		}
		if err := extractZipEntry(zf, filepath.Join(destDir, target)); err != nil {
			return err
		}
		if target == ortDLLFile {
			foundMain = true
		}
	}
	if !foundMain {
		return errors.New("安装包中未找到 onnxruntime.dll")
	}
	return nil
}

func extractZipEntry(zf *zip.File, dst string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, rc)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	return atomicRename(tmp, dst)
}
