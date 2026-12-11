package ui

import (
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestMergeEnv(t *testing.T) {
	var m map[string]any
	yaml.Unmarshal([]byte(`
spec: {template: {spec: {containers: [{name: c, env: [
  {name: DB_PASSWORD, valueFrom: {secretKeyRef: {name: x, key: y}}},
  {name: COIN, value: NIRA},
  {name: PORT, value: "4000"}]}]}}}`), &m)
	if err := mergeEnv(m, map[string]string{"COIN": "TNIRA", "PORT": "", "NEW_B": "2", "NEW_A": "1"}); err != nil {
		t.Fatal(err)
	}
	c := m["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	var names []string
	for _, e := range c["env"].([]any) {
		em := e.(map[string]any)
		names = append(names, em["name"].(string)+"="+func() string { s, _ := em["value"].(string); return s }())
	}
	want := []string{"DB_PASSWORD=", "COIN=TNIRA", "NEW_A=1", "NEW_B=2"} // changed in place, removed, added sorted
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	if mergeEnv(m, map[string]string{"DB_PASSWORD": "x"}) == nil {
		t.Fatal("a Secret's variable was changed")
	}
	if mergeEnv(m, map[string]string{"bad name": "x"}) == nil {
		t.Fatal("a bad name was accepted")
	}
}
