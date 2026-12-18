package api

import (
	"net/http"
)

// routingView returns the mesh routing algorithm, each node's running
// algorithm, any switch in progress and a preview of the paths.
func (s *Server) routingView(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.Routing()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// routingSet switches the mesh to another routing algorithm. The switch is
// staged and watched; it undoes itself if the mesh does not reform.
func (s *Server) routingSet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Routing string `json:"routing"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := s.a.SetRouting(in.Routing); err != nil {
		fail(w, err)
		return
	}
	s.routingView(w, r)
}
