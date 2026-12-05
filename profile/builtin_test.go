// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"os"
	"reflect"
	"testing"
)

func TestBuiltinsParse(t *testing.T) {
	for _, f := range builtinFiles {
		b, err := builtinFS.ReadFile("builtin/" + f + ".json")
		if err != nil {
			t.Fatal(err)
		}
		p, err := Parse(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if !p.Verified {
			t.Errorf("%s: not marked verified", f)
		}
		if p.Source == "" {
			t.Errorf("%s: no source recorded", f)
		}
	}
}

func TestBuiltinIDsMatchOldDrivers(t *testing.T) {
	for _, id := range []string{"samsung-mdc", "lg"} {
		if p, ok := Builtin(id); !ok || p.ID != id {
			t.Errorf("Builtin(%q) = %v, %v", id, p.ID, ok)
		}
	}
	if _, ok := Builtin("acme"); ok {
		t.Error("unknown id found")
	}
	got := Builtins()
	if len(got) != len(builtinFiles) {
		t.Fatalf("Builtins() = %d profiles", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].ID >= got[i].ID {
			t.Errorf("Builtins() not sorted by id: %s, %s", got[i-1].ID, got[i].ID)
		}
	}
}

// The test fixtures in testdata are the built-ins (but for the source line); they must not drift apart.
func TestBuiltinsMatchTestFixtures(t *testing.T) {
	for id, file := range map[string]string{"samsung-mdc": "mdc.json", "lg": "lg.json"} {
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		fx, err := Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		bi, _ := Builtin(id)
		fx.Source, bi.Source = "", ""
		if !reflect.DeepEqual(fx, bi) {
			t.Errorf("%s: built-in differs from testdata/%s", id, file)
		}
	}
}

func TestBuiltinReturnsADeepCopy(t *testing.T) {
	a, ok := Builtin("samsung-mdc")
	if !ok {
		t.Fatal("no samsung-mdc")
	}
	want, _ := Builtin("samsung-mdc")
	a.Name = "changed"
	for k := range a.Inputs {
		a.Inputs[k] = 99
	}
	a.Inputs["extra"] = 1
	if a.Transport.LAN != nil {
		a.Transport.LAN.Port = 1
	}
	if a.Transport.Serial != nil && len(a.Transport.Serial.Bauds) > 0 {
		a.Transport.Serial.Bauds[0] = 1
	}
	for k, c := range a.Commands {
		c.Send = "x"
		if len(c.OK) > 0 {
			c.OK[0] = "x"
		}
		for mk := range c.Map {
			c.Map[mk] = "x"
		}
		a.Commands[k] = c
	}
	delete(a.Commands, "powerOn")
	b, _ := Builtin("samsung-mdc")
	if !reflect.DeepEqual(b, want) {
		t.Fatal("changing a returned built-in changed the next one")
	}
	for _, p := range Builtins() {
		if p.ID == "samsung-mdc" && !reflect.DeepEqual(p, want) {
			t.Fatal("Builtins shares state with a changed copy")
		}
	}
}

// No built-in profile's source document says which input plays from the panel's own storage, so
// none claims one. A profile's author declares it on their own, from the panel's manual or by eye.
func TestBuiltinsClaimNoInternalMedia(t *testing.T) {
	for _, p := range Builtins() {
		if len(p.InternalMedia) != 0 {
			t.Errorf("%s claims internalMedia %v: its source document does not say", p.ID, p.InternalMedia)
		}
	}
}
