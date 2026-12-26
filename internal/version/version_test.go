package version

import (
	"os"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestSourceVersionsMatchChart(t *testing.T) {
	data, err := os.ReadFile("../../charts/restora/Chart.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var chart struct{ Version, AppVersion string }
	if err := yaml.Unmarshal(data, &chart); err != nil {
		t.Fatal(err)
	}
	if Version != chart.AppVersion || Version != chart.Version || Runner("17") != "ghcr.io/madonnaz/restora-runner-postgres:17-"+Version {
		t.Fatalf("CLI %s, chart %+v, runner %s", Version, chart, Runner("17"))
	}
}
