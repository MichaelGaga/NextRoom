package main

import (
	"encoding/base64"
	"unsafe"

	"golang.org/x/sys/windows"
)

func scramble(s string) (string, error) {
	in := []byte(s)
	a := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var b windows.DataBlob
	if err := windows.CryptProtectData(&a, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &b); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(b.Data, b.Size)), nil
}

func unscramble(s string) (string, error) {
	in, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(in) == 0 {
		return "", errPicture
	}
	a := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var b windows.DataBlob
	if err := windows.CryptUnprotectData(&a, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &b); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return string(unsafe.Slice(b.Data, b.Size)), nil
}
