package web

import "embed"

//go:embed settings/* console/* login/*
var Files embed.FS
