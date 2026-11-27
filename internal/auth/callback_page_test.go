package auth

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestWriteCallbackPageRendersLogo guards the OAuth result page: the brand mark
// must be the real vector logo (not the "G2" placeholder) and the tab icon must
// travel as a data URI because the loopback page has no other assets.
func TestWriteCallbackPageRendersLogo(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCallbackPage(rec, 200, "Cuenta vinculada", "Todo listo para <subir> archivos.", true)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `viewBox="0 0 512 512"`) {
		t.Error("inline logo SVG is missing from the callback page")
	}
	if strings.Contains(body, ">G2<") {
		t.Error(`callback page still renders the "G2" text placeholder`)
	}
	if !strings.Contains(body, `href="data:image/svg+xml;base64,`) {
		t.Error("favicon data URI is missing from the callback page")
	}
	if !strings.Contains(body, "Todo listo para &lt;subir&gt; archivos.") {
		t.Error("message was not HTML-escaped")
	}
	if !strings.Contains(body, "badge--ok") {
		t.Error("success badge class is missing")
	}
	if !strings.Contains(body, `id="close-tab"`) {
		t.Error("close tab button is missing from the callback page")
	}
	if !strings.Contains(body, `id="close-hint"`) {
		t.Error("close tab fallback hint is missing from the callback page")
	}
	if strings.Contains(body, `onclick="window.close()"`) {
		t.Error("close button must not rely on a bare window.close(), which browsers block")
	}
}
