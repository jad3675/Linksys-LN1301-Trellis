package api

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// diag sends a diagnostic bundle: ?node=ID for one node, ?node=all for every
// node (primary only), no parameter for this node. The archive is built in
// memory first so a failure is still reported as an error, not as a
// truncated download.
func (s *Server) diag(w http.ResponseWriter, r *http.Request) {
	// Collecting from every node can outlast the server's write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Minute))
	b, err := s.a.Diag(r.Context(), r.URL.Query().Get("node"))
	if err != nil {
		code := errCode(err)
		if errors.Is(err, node.ErrDiagBusy) {
			code = http.StatusTooManyRequests
		}
		httpError(w, code, err.Error())
		return
	}
	var buf bytes.Buffer
	if err := platform.WriteDiagArchive(&buf, b.Name, b.Files, time.Now()); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.tar.gz"`, b.Name))
	w.Header().Set("Content-Length", fmt.Sprint(buf.Len()))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}
