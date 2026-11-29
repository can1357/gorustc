package mir

import (
	"internal/testenv"
	"os/exec"
	"testing"
)

func TestCodecGenUpToDate(t *testing.T) {
	testenv.MustHaveGoRun(t)
	cmd := exec.Command(testenv.GoToolPath(t), "run", "./internal/codecgen", "-check")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("codec_gen.go is stale (run `go generate` in package mir): %v\n%s", err, out)
	}
}
