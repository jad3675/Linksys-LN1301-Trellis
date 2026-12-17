package config

import (
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	a := &Cluster{ID: "c", Version: 3, Country: "US", Roaming: false, AdminHash: "h1",
		SSIDs: []SSID{{ID: "s1", Name: "Home", Security: "sae", Key: "old-secret-key", Bands: []string{"2g", "5g"}}},
		Nodes: []Node{{ID: "n1", Name: "Office", Channel5G: "36"}, {ID: "n2", Name: "Den"}},
		Wifi:  Wifi{Steer: "observe"}}
	b := a.Clone()
	b.Version = 4
	b.Roaming = true
	b.AdminHash = "h2"
	b.SSIDs[0].Key = "new-secret-key"
	b.SSIDs[0].Name = "Home2"
	b.Nodes[0].Channel5G = "52"
	b.Nodes = append(b.Nodes[:1], Node{ID: "n3", Name: "Garage"})
	b.Wifi.Steer = "on"
	got := strings.Join(Diff(a, b), "\n")
	for _, want := range []string{
		"roaming: off → on",
		"admin hash: changed",
		"ssids: renamed Home → Home2",
		"ssids[Home] › key: changed",
		"nodes[Office] › channel 5 GHz: 36 → 52",
		"nodes: removed Den",
		"nodes: added Garage",
		"wifi › steer: observe → on",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, leak := range []string{"secret-key", "h1", "h2", "version"} {
		if strings.Contains(got, leak) {
			t.Errorf("diff shows %q:\n%s", leak, got)
		}
	}
	if d := Diff(a, a.Clone()); len(d) != 0 {
		t.Errorf("identical documents differ: %v", d)
	}
	if !IsSecretName("webhook_url") || !IsSecretName("url") || IsSecretName("survey_at") {
		t.Error("secret names")
	}
}
