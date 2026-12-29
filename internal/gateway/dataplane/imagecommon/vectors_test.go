package imagecommon

import (
	"errors"
	"testing"

	mt "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestFunctions(t *testing.T) {
	for name, handler := range (testvec.Handlers{
		"imageTargetPicker":                        checkPicker,
		"openaiImagesUsageOptions":                 func(c *testvec.Case) { mt.Usage(c, OpenAIImagesUsageOptions) },
		"prepareOpenAIImagesEditsUploadFromInline": checkFiles,
		"resolveOpenAIImagesEditsSourcesToInline":  checkFiles,
	}) {
		testvec.RunFile(t, "../image/testdata/vectors/"+name+".json", testvec.Options{}, handler)
	}
}

func checkPicker(c *testvec.Case) {
	switch c.Raw.Field("symbol") {
	case "IMAGE_GENERATION_TARGET_PREFERENCE":
		c.Check(ImageGenerationTargetPreference, nil)
		return
	case "IMAGE_EDIT_TARGET_PREFERENCE":
		c.Check(ImageEditTargetPreference, nil)
		return
	}
	var targets []core.ProtocolOp
	for _, v := range testvec.Arg[*j.Array](c, 1).All() {
		targets = append(targets, core.ProtocolOp(v.(string)))
	}
	picker := ImageTargetPicker(core.ProtocolOp(testvec.Arg[string](c, 0)), targets)
	model := testvec.Arg[*j.Object](c, 2)
	op, err := picker.Pick(model)
	var result any = string(op)
	if err != nil {
		result = err
	}
	c.Check(mt.Obj("canServe", picker.CanServe(model), "pick", result), nil)
}

func checkFiles(c *testvec.Case) {
	e := mt.NewEnvironment(c)
	var err error
	got := mt.Obj("type", "ok")
	if c.Raw.Field("symbol") == "prepareOpenAIImagesEditsUploadFromInline" {
		raw := testvec.Arg[*j.Object](c, 0)
		file, failure := PrepareOpenAIImagesEditsUploadFromInline(e.Context, images.InlineImage{MIMEType: mt.Text(raw, "mimeType"), Data: raw.Field("data")}, testvec.IntArg(c, 1), e.Services)
		err = failure
		if err == nil {
			got.Set("file", mt.Payload(file))
		}
	} else {
		resolved, failure := ResolveOpenAIImagesEditsSourcesToInline(e.Context, mt.Sources(testvec.Arg[*j.Array](c, 0)), e.Services)
		err = failure
		a := j.NewArray()
		for _, image := range resolved {
			a.Append(mt.Obj("mimeType", image.MIMEType, "data", image.Data))
		}
		got.Set("images", a)
		c.Diff("requests", c.Raw.Field("requests"), e.Requests)
	}
	if failure, ok := errors.AsType[*shared.InputError](err); ok {
		got = mt.Obj("type", "input-error", "message", failure.Message, "param", failure.Param, "code", failure.Code)
		err = nil
	} else if err != nil && e.Context.Err() != nil {
		got = mt.Obj("type", "aborted")
		err = nil
	}
	if c.Raw.Has("trace") {
		c.Diff("trace", c.Raw.Field("trace"), e.Trace)
	}
	c.Check(got, err)
}
