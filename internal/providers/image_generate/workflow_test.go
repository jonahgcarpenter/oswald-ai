package image_generate

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestBuildMutatesOnlyAllowedWorkflowFields(t *testing.T) {
	for _, test := range []struct {
		mode Mode
	}{
		{mode: TextToImage},
		{mode: ImageToImage},
	} {
		t.Run(string(test.mode), func(t *testing.T) {
			workflow, err := NewWorkflow(test.mode)
			if err != nil {
				t.Fatal(err)
			}
			expected := cloneNodes(t, workflow.nodes)
			built, seed, err := workflow.build("positive", "landscape")
			if err != nil {
				t.Fatal(err)
			}
			if test.mode == TextToImage {
				for _, id := range []string{"7", "8"} {
					expected[id].Inputs["width"], expected[id].Inputs["height"] = float64(1280), float64(720)
				}
				expected["5"].Inputs["text"] = "positive"
				expected["9"].Inputs["noise_seed"] = seed
			} else {
				for _, id := range []string{"6", "12", "13"} {
					expected[id].Inputs["width"], expected[id].Inputs["height"] = float64(1280), float64(720)
				}
				expected["8"].Inputs["text"] = "positive"
				expected["14"].Inputs["noise_seed"] = seed
				expected["5"].Inputs["image"] = InputImageReference
			}
			if !reflect.DeepEqual(built, expected) {
				t.Fatalf("workflow contained mutations outside the approved fields\nbuilt=%+v\nwant=%+v", built, expected)
			}
			if reflect.DeepEqual(workflow.nodes, built) {
				t.Fatal("immutable template unexpectedly matched the mutated workflow")
			}
		})
	}
}

func cloneNodes(t *testing.T, nodes map[string]node) map[string]node {
	t.Helper()
	data, err := json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}
	var cloned map[string]node
	if err := json.Unmarshal(data, &cloned); err != nil {
		t.Fatal(err)
	}
	return cloned
}

func TestBuildWorkflows(t *testing.T) {
	text, err := NewWorkflow(TextToImage)
	if err != nil {
		t.Fatal(err)
	}
	built, seed, err := text.build("positive", "square")
	if err != nil {
		t.Fatal(err)
	}
	if built["5"].Inputs["text"] != "positive" {
		t.Fatalf("prompt not replaced: %+v", built["5"])
	}
	for _, id := range []string{"7", "8"} {
		if got := built[id].Inputs["width"]; got != float64(1024) {
			t.Errorf("node %s width = %v, want 1024", id, got)
		}
		if got := built[id].Inputs["height"]; got != float64(1024) {
			t.Errorf("node %s height = %v, want 1024", id, got)
		}
	}
	for key, want := range map[string]interface{}{
		"steps": float64(4), "width": float64(1024), "height": float64(1024),
	} {
		if got := built["8"].Inputs[key]; got != want {
			t.Errorf("scheduler %s = %v, want %v", key, got, want)
		}
	}
	if built["9"].Inputs["noise_seed"] != seed {
		t.Errorf("text seed = %v, want %v", built["9"].Inputs["noise_seed"], seed)
	}
	if text.outputNodeID() != "14" {
		t.Fatalf("text output node = %q", text.outputNodeID())
	}

	image, err := NewWorkflow(ImageToImage)
	if err != nil {
		t.Fatal(err)
	}
	built, seed, err = image.build("transform", "portrait")
	if err != nil {
		t.Fatal(err)
	}
	if built["5"].Inputs["image"] != InputImageReference || built["8"].Inputs["text"] != "transform" || built["14"].Inputs["noise_seed"] != seed {
		t.Fatalf("image workflow contract changed: %+v", built)
	}
	for _, id := range []string{"6", "12", "13"} {
		if built[id].Inputs["width"] != float64(720) || built[id].Inputs["height"] != float64(1280) {
			t.Errorf("node %s dims = %vx%v", id, built[id].Inputs["width"], built[id].Inputs["height"])
		}
	}
	if image.outputNodeID() != "19" {
		t.Fatalf("image output node = %q", image.outputNodeID())
	}
	if image.nodes["5"].Inputs["image"] == "transform" {
		t.Fatal("template was mutated")
	}
}

func TestAspectRatioBuildClonesBothWorkflowModes(t *testing.T) {
	for _, mode := range []Mode{TextToImage, ImageToImage} {
		dimensionNodes := []string{"7", "8"}
		if mode == ImageToImage {
			dimensionNodes = []string{"6", "12", "13"}
		}
		workflow, err := NewWorkflow(mode)
		if err != nil {
			t.Fatal(err)
		}
		original := cloneNodes(t, workflow.nodes)
		for _, tc := range []struct {
			aspect        string
			width, height int
		}{
			{"landscape", 1280, 720}, {"square", 1024, 1024}, {"portrait", 720, 1280},
		} {
			t.Run(string(mode)+"/"+tc.aspect, func(t *testing.T) {
				built, seed, err := workflow.build("positive", tc.aspect)
				if err != nil {
					t.Fatal(err)
				}
				want := cloneNodes(t, original)
				for _, id := range dimensionNodes {
					want[id].Inputs["width"], want[id].Inputs["height"] = float64(tc.width), float64(tc.height)
				}
				if mode == TextToImage {
					want["5"].Inputs["text"], want["9"].Inputs["noise_seed"] = "positive", seed
				} else {
					want["8"].Inputs["text"], want["14"].Inputs["noise_seed"] = "positive", seed
					want["5"].Inputs["image"] = InputImageReference
				}
				if !reflect.DeepEqual(built, want) || !reflect.DeepEqual(workflow.nodes, original) {
					t.Fatal("workflow changed beyond approved fields or template mutated")
				}
			})
		}
		for _, aspect := range []string{"", "wide", "LANDSCAPE"} {
			if _, _, err := workflow.build("positive", aspect); err == nil {
				t.Fatalf("accepted aspect %q", aspect)
			}
		}
	}
}

func TestWorkflowValidationRejectsUnsafeBounds(t *testing.T) {
	w, err := NewWorkflow(TextToImage)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []interface{}{float64(4096), float64(433), float64(1296), float64(1280.5), math.NaN(), math.Inf(1), "1024"} {
		w.nodes["7"].Inputs["width"] = size
		if err := w.validate(); err == nil {
			t.Fatalf("unsafe width %v accepted", size)
		}
	}
	w.nodes["7"].Inputs["width"] = float64(1280)
	w.nodes["7"].Inputs["height"] = float64(720)
	w.nodes["8"].Inputs["width"] = float64(1280)
	w.nodes["8"].Inputs["height"] = float64(720)
	if err := w.validate(); err != nil {
		t.Fatalf("exact 16:9 rejected: %v", err)
	}
	w.nodes["8"].Inputs["height"] = float64(1280)
	if err := w.validate(); err == nil {
		t.Fatal("mismatched scheduler dimensions accepted")
	}
	w.nodes["8"].Inputs["height"] = float64(720)
	w.nodes["7"].Inputs["height"] = float64(1280)
	w.nodes["8"].Inputs["height"] = float64(1280)
	if err := w.validate(); err == nil {
		t.Fatal("excess pixel count accepted")
	}
}

func TestNewWorkflowModelsAndMode(t *testing.T) {
	if _, err := NewWorkflow("invalid"); err == nil {
		t.Fatal("accepted invalid mode")
	}
	for _, mode := range []Mode{TextToImage, ImageToImage} {
		w, err := NewWorkflow(mode)
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range []struct{ id, key, want string }{
			{"1", "unet_name", "flux-2-klein-4b-Q6_K.gguf"},
			{"2", "clip_name", "qwen3-4b-heretic_fp8_e4m3fn.safetensors"},
			{"2", "type", "flux2"},
			{"3", "vae_name", "flux2-vae.safetensors"},
			{"4", "lora_name", "ExcellentFullNude_F2K4B_1.safetensors"},
		} {
			if got := w.nodes[check.id].Inputs[check.key]; got != check.want {
				t.Errorf("node %s %s = %v, want %s", check.id, check.key, got, check.want)
			}
		}
	}
}

func TestWorkflowValidationRejectsChangedModelsSamplingAndConnections(t *testing.T) {
	for _, mode := range []Mode{TextToImage, ImageToImage} {
		positive, zeroOut, latent, scheduler, noise, sampler, guider, custom, decoded, output := "5", "6", "7", "8", "9", "10", "11", "12", "13", "14"
		if mode == ImageToImage {
			positive, zeroOut, latent, scheduler, noise, sampler, guider, custom, decoded, output = "8", "9", "12", "13", "14", "15", "16", "17", "18", "19"
		}
		for _, tc := range []struct {
			name, id, key string
			value         interface{}
		}{
			{"model", "1", "unet_name", "different.gguf"},
			{"encoder", "2", "clip_name", "different.safetensors"},
			{"encoder type", "2", "type", "sd3"},
			{"vae", "3", "vae_name", "different.safetensors"},
			{"lora", "4", "lora_name", "different.safetensors"},
			{"lora strength", "4", "strength_model", float64(0)},
			{"lora model link", "4", "model", []interface{}{"2", float64(0)}},
			{"steps", scheduler, "steps", float64(20)},
			{"cfg", guider, "cfg", float64(7)},
			{"sampler", sampler, "sampler_name", "dpmpp_2m"},
			{"seed", noise, "noise_seed", float64(-1)},
			{"seed fraction", noise, "noise_seed", 1.5},
			{"prompt type", positive, "text", float64(1)},
			{"positive clip", positive, "clip", []interface{}{"1", float64(0)}},
			{"zero out conditioning", zeroOut, "conditioning", []interface{}{"1", float64(0)}},
			{"guider model", guider, "model", []interface{}{"1", float64(0)}},
			{"guider positive", guider, "positive", []interface{}{"1", float64(0)}},
			{"guider negative", guider, "negative", []interface{}{"1", float64(0)}},
			{"sampler noise", custom, "noise", []interface{}{"1", float64(0)}},
			{"sampler guider", custom, "guider", []interface{}{"1", float64(0)}},
			{"sampler sampler", custom, "sampler", []interface{}{"1", float64(0)}},
			{"sampler sigmas", custom, "sigmas", []interface{}{"1", float64(0)}},
			{"decode samples", decoded, "samples", []interface{}{"1", float64(0)}},
			{"decode vae", decoded, "vae", []interface{}{"1", float64(0)}},
			{"output images", output, "images", []interface{}{"1", float64(0)}},
			{"batch size", latent, "batch_size", float64(2)},
		} {
			t.Run(string(mode)+"/"+tc.name, func(t *testing.T) {
				workflow, err := NewWorkflow(mode)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := workflow.nodes[tc.id].Inputs[tc.key]; !ok {
					t.Fatalf("test references missing input %s.%s", tc.id, tc.key)
				}
				workflow.nodes[tc.id].Inputs[tc.key] = tc.value
				if err := workflow.validate(); err == nil {
					t.Fatal("invalid workflow accepted")
				}
			})
		}
	}
}

func TestImageWorkflowValidationRequiresReferenceLatentAndScaleContract(t *testing.T) {
	for _, tc := range []struct {
		name, id, key string
		value         interface{}
	}{
		{"source image", "5", "image", float64(1)},
		{"scale method", "6", "upscale_method", "bilinear"},
		{"scale crop", "6", "crop", "disabled"},
		{"scale image link", "6", "image", []interface{}{"3", float64(0)}},
		{"encode pixels", "7", "pixels", []interface{}{"5", float64(0)}},
		{"encode vae", "7", "vae", []interface{}{"1", float64(0)}},
		{"positive reference", "10", "conditioning", []interface{}{"9", float64(0)}},
		{"positive latent", "10", "latent", []interface{}{"12", float64(0)}},
		{"negative reference", "11", "conditioning", []interface{}{"8", float64(0)}},
		{"negative latent", "11", "latent", []interface{}{"12", float64(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workflow, err := NewWorkflow(ImageToImage)
			if err != nil {
				t.Fatal(err)
			}
			workflow.nodes[tc.id].Inputs[tc.key] = tc.value
			if err := workflow.validate(); err == nil {
				t.Fatal("invalid image workflow accepted")
			}
		})
	}
}
