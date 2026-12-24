package profiles

import (
	"strings"
	"testing"

	"dbpad/internal/core"
)

func TestS3ProfileRules(t *testing.T) {
	valid := Input{Name: "Backups", Kind: core.KindS3, Database: "bucket/backups", Region: "ap-south-1", AWSProfile: "read", Engine: core.EngineExperimental}
	if err := valid.Validate(); err != nil {
		t.Fatalf("a bucket without a host is a valid S3 connection: %v", err)
	}
	if profile := valid.ToProfile("id", "personal"); profile.Region != "ap-south-1" || profile.AWSProfile != "read" || profile.Engine != core.EngineExperimental {
		t.Errorf("S3 settings were not kept: %+v", profile)
	}
	for name, test := range map[string]struct {
		input Input
		want  string
	}{
		"no bucket":          {Input{Name: "x", Kind: core.KindS3, Database: " / "}, "bucket is required"},
		"unknown engine":     {Input{Name: "x", Kind: core.KindS3, Database: "b", Engine: "spark"}, "engine must be"},
		"engine on postgres": {Input{Name: "x", Kind: core.KindPostgres, Host: "h", Engine: core.EngineExperimental}, "apply to S3 only"},
	} {
		if err := test.input.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, test.want)
		}
	}
}
