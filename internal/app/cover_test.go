package app

import (
	"testing"

	"mgb-light/internal/config"
)

func TestCoverRequestHeadersUseTheSourceOwnReferer(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	application.Config.Sources["sehuatang"] = config.Source{BaseURL: "https://sehuatang.net"}
	application.Config.Sources["agaghhh"] = config.Source{BaseURL: "https://agaghhh.invalid"}
	application.Config.Sources["x1080"] = config.Source{BaseURL: "https://1080xin.invalid"}

	x1080 := application.coverRequestHeaders("x1080", "https://sehuatang.net/thread/1", "https://1080xin.invalid/a.jpg")
	if got := x1080["Referer"]; got != "https://1080xin.invalid/" {
		t.Fatalf("x1080 referer = %q, want its own source origin", got)
	}
	if got := x1080["Cookie"]; got != "" {
		t.Fatalf("x1080 received Sehuatang credentials: %q", got)
	}
	agaghhh := application.coverRequestHeaders("agaghhh", "", "https://agaghhh.invalid/a.jpg")
	if got := agaghhh["Referer"]; got != "https://agaghhh.invalid/" {
		t.Fatalf("agaghhh referer = %q", got)
	}
	sehuatang := application.coverRequestHeaders("sehuatang", "", "https://sehuatang.net/a.jpg")
	if got := sehuatang["Referer"]; got != "https://sehuatang.net/" {
		t.Fatalf("sehuatang referer = %q", got)
	}
}

func TestCoverRequestHeadersWithoutConfiguredX1080FallsBackToAgaghhh(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	application.Config.Sources["agaghhh"] = config.Source{BaseURL: "https://agaghhh.invalid"}
	delete(application.Config.Sources, "x1080")
	headers := application.coverRequestHeaders("x1080", "", "https://agaghhh.invalid/a.jpg")
	if got := headers["Referer"]; got != "https://agaghhh.invalid/" {
		t.Fatalf("x1080 fallback referer = %q", got)
	}
	if headers["Cookie"] != "" {
		t.Fatalf("x1080 fallback received credentials: %q", headers["Cookie"])
	}
}
