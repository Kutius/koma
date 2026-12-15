//go:build !windows && !darwin

package winapi

import (
	"errors"
	"image"
)

// ErrOCRNoLanguage indicates Windows has no OCR language pack installed.
var ErrOCRNoLanguage = errors.New("OCR is only supported on Windows")

// RecognizeText is a non-Windows compile stub.
func RecognizeText(img *image.RGBA) (OCRResult, error) {
	return OCRResult{}, ErrOCRNoLanguage
}
