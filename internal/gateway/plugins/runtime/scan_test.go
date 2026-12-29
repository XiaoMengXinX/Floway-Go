package runtime

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"testing"
)

func TestEntryVectors(t *testing.T) {
	s := testvec.Arg[string]
	opts := testvec.Options{Parallel: true}
	testvec.RunFile(t, "testdata/vectors/scanPluginEntryModule.json", opts, func(c *testvec.Case) {
		c.Check(ScanPluginEntryModule(s(c, 0), s(c, 1)), nil)
	})
	testvec.RunFile(t, "testdata/vectors/auditEntryModuleSource.json", opts, func(c *testvec.Case) {
		c.Check(AuditEntryModuleSource(s(c, 0), s(c, 1), s(c, 2)), nil)
	})
}
