//go:build !windows

package plugin

import (
	"errors"
	"image"
)

type SharedImage struct {
	Name   string
	Width  int
	Height int
	Stride int
}

func NewSharedImage(_ *image.RGBA) (*SharedImage, error) {
	return nil, errors.New("shared memory transport is only supported on Windows")
}

func ReadSharedImage(_ string) (*image.RGBA, error) {
	return nil, errors.New("shared memory transport is only supported on Windows")
}

func (s *SharedImage) Close() {}
