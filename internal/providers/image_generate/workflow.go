package image_generate

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
)

const (
	fluxModelFile       = "flux-2-klein-4b-Q6_K.gguf"
	fluxEncoderFile     = "qwen3-4b-heretic_fp8_e4m3fn.safetensors"
	fluxVAEFile         = "flux2-vae.safetensors"
	fluxLoRAFile        = "ExcellentFullNude_F2K4B_1.safetensors"
	fluxLoRAStrength    = 1.0
	fluxSteps           = 4
	fluxCFG             = 1
	fluxTextOutputNode  = "14"
	fluxImageOutputNode = "19"
)

type node struct {
	Inputs    map[string]interface{} `json:"inputs"`
	ClassType string                 `json:"class_type"`
	Meta      map[string]interface{} `json:"_meta,omitempty"`
}

// Workflow is an immutable, runtime-built ComfyUI API graph.
type Workflow struct {
	mode  Mode
	nodes map[string]node
}

// NewWorkflow builds a fixed FLUX.2 Klein 4B graph with deployment-owned models.
func NewWorkflow(mode Mode) (*Workflow, error) {
	link := func(id string, output float64) []interface{} { return []interface{}{id, output} }
	n := func(class string, inputs map[string]interface{}) node { return node{ClassType: class, Inputs: inputs} }
	nodes := map[string]node{
		"1": n("UnetLoaderGGUF", map[string]interface{}{"unet_name": fluxModelFile}),
		"2": n("CLIPLoader", map[string]interface{}{"clip_name": fluxEncoderFile, "type": "flux2"}),
		"3": n("VAELoader", map[string]interface{}{"vae_name": fluxVAEFile}),
		"4": n("LoraLoaderModelOnly", map[string]interface{}{"lora_name": fluxLoRAFile, "strength_model": fluxLoRAStrength, "model": link("1", 0)}),
	}
	guiderModel := link("4", 0)
	switch mode {
	case TextToImage:
		nodes["5"] = n("CLIPTextEncode", map[string]interface{}{"text": "", "clip": link("2", 0)})
		nodes["6"] = n("ConditioningZeroOut", map[string]interface{}{"conditioning": link("5", 0)})
		nodes["7"] = n("EmptyFlux2LatentImage", map[string]interface{}{"width": float64(1280), "height": float64(720), "batch_size": float64(1)})
		nodes["8"] = n("Flux2Scheduler", map[string]interface{}{"steps": float64(fluxSteps), "width": float64(1280), "height": float64(720)})
		nodes["9"] = n("RandomNoise", map[string]interface{}{"noise_seed": float64(0)})
		nodes["10"] = n("KSamplerSelect", map[string]interface{}{"sampler_name": "euler"})
		nodes["11"] = n("CFGGuider", map[string]interface{}{"cfg": float64(fluxCFG), "model": guiderModel, "positive": link("5", 0), "negative": link("6", 0)})
		nodes["12"] = n("SamplerCustomAdvanced", map[string]interface{}{"noise": link("9", 0), "guider": link("11", 0), "sampler": link("10", 0), "sigmas": link("8", 0), "latent_image": link("7", 0)})
		nodes["13"] = n("VAEDecode", map[string]interface{}{"samples": link("12", 0), "vae": link("3", 0)})
		nodes["14"] = n("SaveImage", map[string]interface{}{"filename_prefix": "Oswald/Flux2-Klein-text", "images": link("13", 0)})
	case ImageToImage:
		nodes["5"] = n("LoadImage", map[string]interface{}{"image": InputImageReference})
		nodes["6"] = n("ImageScale", map[string]interface{}{"upscale_method": "lanczos", "width": float64(1280), "height": float64(720), "crop": "center", "image": link("5", 0)})
		nodes["7"] = n("VAEEncode", map[string]interface{}{"pixels": link("6", 0), "vae": link("3", 0)})
		nodes["8"] = n("CLIPTextEncode", map[string]interface{}{"text": "", "clip": link("2", 0)})
		nodes["9"] = n("ConditioningZeroOut", map[string]interface{}{"conditioning": link("8", 0)})
		nodes["10"] = n("ReferenceLatent", map[string]interface{}{"conditioning": link("8", 0), "latent": link("7", 0)})
		nodes["11"] = n("ReferenceLatent", map[string]interface{}{"conditioning": link("9", 0), "latent": link("7", 0)})
		nodes["12"] = n("EmptyFlux2LatentImage", map[string]interface{}{"width": float64(1280), "height": float64(720), "batch_size": float64(1)})
		nodes["13"] = n("Flux2Scheduler", map[string]interface{}{"steps": float64(fluxSteps), "width": float64(1280), "height": float64(720)})
		nodes["14"] = n("RandomNoise", map[string]interface{}{"noise_seed": float64(0)})
		nodes["15"] = n("KSamplerSelect", map[string]interface{}{"sampler_name": "euler"})
		nodes["16"] = n("CFGGuider", map[string]interface{}{"cfg": float64(fluxCFG), "model": guiderModel, "positive": link("10", 0), "negative": link("11", 0)})
		nodes["17"] = n("SamplerCustomAdvanced", map[string]interface{}{"noise": link("14", 0), "guider": link("16", 0), "sampler": link("15", 0), "sigmas": link("13", 0), "latent_image": link("12", 0)})
		nodes["18"] = n("VAEDecode", map[string]interface{}{"samples": link("17", 0), "vae": link("3", 0)})
		nodes["19"] = n("SaveImage", map[string]interface{}{"filename_prefix": "Oswald/Flux2-Klein-edit", "images": link("18", 0)})
	default:
		return nil, fmt.Errorf("unsupported workflow mode %q: %w", mode, errWorkflowMode)
	}
	w := &Workflow{mode: mode, nodes: nodes}
	if err := w.validate(); err != nil {
		return nil, fmt.Errorf("validate ComfyUI %s workflow: %w", mode, err)
	}
	return w, nil
}

func (w *Workflow) outputNodeID() string {
	if w.mode == ImageToImage {
		return fluxImageOutputNode
	}
	return fluxTextOutputNode
}

// build returns a deep copy with only request-controlled fields changed.
func (w *Workflow) build(prompt, aspect string) (map[string]node, uint32, error) {
	width, height := float64(0), float64(0)
	switch aspect {
	case "landscape":
		width, height = 1280, 720
	case "square":
		width, height = 1024, 1024
	case "portrait":
		width, height = 720, 1280
	default:
		return nil, 0, errWorkflowAspect
	}
	encoded, err := json.Marshal(w.nodes)
	if err != nil {
		return nil, 0, errWorkflowClone
	}
	var nodes map[string]node
	if err := json.Unmarshal(encoded, &nodes); err != nil {
		return nil, 0, errWorkflowClone
	}
	seedBytes := [4]byte{}
	if _, err := rand.Read(seedBytes[:]); err != nil {
		return nil, 0, fmt.Errorf("generate ComfyUI seed: %w", err)
	}
	seed := binary.BigEndian.Uint32(seedBytes[:])
	if w.mode == TextToImage {
		nodes["7"].Inputs["width"], nodes["7"].Inputs["height"] = width, height
		nodes["8"].Inputs["width"], nodes["8"].Inputs["height"] = width, height
		nodes["5"].Inputs["text"] = prompt
		nodes["9"].Inputs["noise_seed"] = seed
	} else {
		nodes["6"].Inputs["width"], nodes["6"].Inputs["height"] = width, height
		nodes["12"].Inputs["width"], nodes["12"].Inputs["height"] = width, height
		nodes["13"].Inputs["width"], nodes["13"].Inputs["height"] = width, height
		nodes["8"].Inputs["text"] = prompt
		nodes["14"].Inputs["noise_seed"] = seed
		nodes["5"].Inputs["image"] = InputImageReference
	}
	return nodes, seed, nil
}

func (w *Workflow) validate() error {
	classes := map[string]string{
		"1": "UnetLoaderGGUF",
		"2": "CLIPLoader",
		"3": "VAELoader",
		"4": "LoraLoaderModelOnly",
	}
	var positive, zeroOut, latent, scheduler, noise, sampler, guider, customSampler, decoded, output string
	var dimensionNodes []string
	var connections []connectionCheck
	switch w.mode {
	case TextToImage:
		positive, zeroOut, latent, scheduler = "5", "6", "7", "8"
		noise, sampler, guider, customSampler, decoded, output = "9", "10", "11", "12", "13", "14"
		classes["5"], classes["6"], classes["7"], classes["8"] = "CLIPTextEncode", "ConditioningZeroOut", "EmptyFlux2LatentImage", "Flux2Scheduler"
		classes["9"], classes["10"], classes["11"], classes["12"] = "RandomNoise", "KSamplerSelect", "CFGGuider", "SamplerCustomAdvanced"
		classes["13"], classes["14"] = "VAEDecode", "SaveImage"
		dimensionNodes = []string{"7", "8"}
		connections = []connectionCheck{
			{w.nodes[positive].Inputs, "clip", "2", 0},
			{w.nodes[zeroOut].Inputs, "conditioning", positive, 0},
			{w.nodes[guider].Inputs, "positive", positive, 0},
			{w.nodes[guider].Inputs, "negative", zeroOut, 0},
			{w.nodes[customSampler].Inputs, "latent_image", latent, 0},
		}
	case ImageToImage:
		positive, zeroOut, latent, scheduler = "8", "9", "12", "13"
		noise, sampler, guider, customSampler, decoded, output = "14", "15", "16", "17", "18", "19"
		classes["5"], classes["6"], classes["7"] = "LoadImage", "ImageScale", "VAEEncode"
		classes["8"], classes["9"], classes["10"], classes["11"] = "CLIPTextEncode", "ConditioningZeroOut", "ReferenceLatent", "ReferenceLatent"
		classes["12"], classes["13"], classes["14"], classes["15"] = "EmptyFlux2LatentImage", "Flux2Scheduler", "RandomNoise", "KSamplerSelect"
		classes["16"], classes["17"], classes["18"], classes["19"] = "CFGGuider", "SamplerCustomAdvanced", "VAEDecode", "SaveImage"
		dimensionNodes = []string{"6", "12", "13"}
		connections = []connectionCheck{
			{w.nodes["6"].Inputs, "image", "5", 0},
			{w.nodes["7"].Inputs, "pixels", "6", 0},
			{w.nodes["7"].Inputs, "vae", "3", 0},
			{w.nodes[positive].Inputs, "clip", "2", 0},
			{w.nodes[zeroOut].Inputs, "conditioning", positive, 0},
			{w.nodes["10"].Inputs, "conditioning", positive, 0},
			{w.nodes["10"].Inputs, "latent", "7", 0},
			{w.nodes["11"].Inputs, "conditioning", zeroOut, 0},
			{w.nodes["11"].Inputs, "latent", "7", 0},
			{w.nodes[guider].Inputs, "positive", "10", 0},
			{w.nodes[guider].Inputs, "negative", "11", 0},
			{w.nodes[customSampler].Inputs, "latent_image", latent, 0},
		}
	default:
		return fmt.Errorf("unsupported workflow mode %q: %w", w.mode, errWorkflowMode)
	}
	for id, class := range classes {
		if err := w.requireNode(id, class); err != nil {
			return err
		}
	}
	for _, check := range []struct{ id, key, value string }{
		{"1", "unet_name", fluxModelFile},
		{"2", "clip_name", fluxEncoderFile},
		{"2", "type", "flux2"},
		{"3", "vae_name", fluxVAEFile},
		{"4", "lora_name", fluxLoRAFile},
	} {
		if err := exactString(w.nodes[check.id].Inputs, check.key, check.value); err != nil {
			return err
		}
	}
	if err := exactNumber(w.nodes["4"].Inputs, "strength_model", fluxLoRAStrength); err != nil {
		return err
	}
	if err := exactNumber(w.nodes[latent].Inputs, "batch_size", 1); err != nil {
		return err
	}
	if err := stringInput(w.nodes[positive].Inputs, "text"); err != nil {
		return err
	}
	if err := exactNumber(w.nodes[scheduler].Inputs, "steps", fluxSteps); err != nil {
		return err
	}
	if err := boundedInteger(w.nodes[noise].Inputs, "noise_seed", 0, math.MaxUint32); err != nil {
		return err
	}
	if err := exactString(w.nodes[sampler].Inputs, "sampler_name", "euler"); err != nil {
		return err
	}
	if err := exactNumber(w.nodes[guider].Inputs, "cfg", fluxCFG); err != nil {
		return err
	}
	for _, id := range dimensionNodes {
		if err := dimensions(w.nodes[id].Inputs); err != nil {
			return err
		}
	}
	if err := sameDimensions(w.nodes, dimensionNodes); err != nil {
		return err
	}
	if w.mode == ImageToImage {
		if err := stringInput(w.nodes["5"].Inputs, "image"); err != nil {
			return err
		}
		if err := exactString(w.nodes["6"].Inputs, "upscale_method", "lanczos"); err != nil {
			return err
		}
		if err := exactString(w.nodes["6"].Inputs, "crop", "center"); err != nil {
			return err
		}
	}
	connections = append(connections,
		connectionCheck{w.nodes["4"].Inputs, "model", "1", 0},
		connectionCheck{w.nodes[guider].Inputs, "model", "4", 0},
		connectionCheck{w.nodes[customSampler].Inputs, "noise", noise, 0},
		connectionCheck{w.nodes[customSampler].Inputs, "guider", guider, 0},
		connectionCheck{w.nodes[customSampler].Inputs, "sampler", sampler, 0},
		connectionCheck{w.nodes[customSampler].Inputs, "sigmas", scheduler, 0},
		connectionCheck{w.nodes[decoded].Inputs, "samples", customSampler, 0},
		connectionCheck{w.nodes[decoded].Inputs, "vae", "3", 0},
		connectionCheck{w.nodes[output].Inputs, "images", decoded, 0},
	)
	if err := validateConnections(connections); err != nil {
		return err
	}
	return nil
}

func sameDimensions(nodes map[string]node, ids []string) error {
	first := nodes[ids[0]].Inputs
	for _, id := range ids[1:] {
		if !reflect.DeepEqual(first["width"], nodes[id].Inputs["width"]) || !reflect.DeepEqual(first["height"], nodes[id].Inputs["height"]) {
			return errWorkflowDims
		}
	}
	return nil
}

func (w *Workflow) requireNode(id, class string) error {
	n, ok := w.nodes[id]
	if !ok || n.ClassType != class || n.Inputs == nil {
		return fmt.Errorf("node %s must be %s with inputs: %w", id, class, errWorkflowNode)
	}
	return nil
}

func exactString(inputs map[string]interface{}, key, want string) error {
	if got, ok := inputs[key].(string); !ok || got != want {
		return fmt.Errorf("%s must be %q: %w", key, want, errWorkflowField)
	}
	return nil
}

func stringInput(inputs map[string]interface{}, key string) error {
	if _, ok := inputs[key].(string); !ok {
		return fmt.Errorf("%s must be a string: %w", key, errWorkflowField)
	}
	return nil
}

func exactNumber(inputs map[string]interface{}, key string, want float64) error {
	if got, ok := inputs[key].(float64); !ok || got != want {
		return fmt.Errorf("%s must be %v: %w", key, want, errWorkflowField)
	}
	return nil
}

func boundedNumber(inputs map[string]interface{}, key string, minimum, maximum float64) error {
	got, ok := inputs[key].(float64)
	if !ok || math.IsNaN(got) || math.IsInf(got, 0) || got < minimum || got > maximum {
		return fmt.Errorf("%s must be between %v and %v: %w", key, minimum, maximum, errWorkflowField)
	}
	return nil
}

func dimensions(inputs map[string]interface{}) error {
	if err := boundedInteger(inputs, "width", 64, 1280); err != nil {
		return err
	}
	if err := boundedInteger(inputs, "height", 64, 1280); err != nil {
		return err
	}
	width := int(inputs["width"].(float64))
	height := int(inputs["height"].(float64))
	if width%16 != 0 || height%16 != 0 {
		return errWorkflowDims
	}
	if width*height > 1024*1024 {
		return errWorkflowPixels
	}
	return nil
}

type connectionCheck struct {
	inputs map[string]interface{}
	key    string
	nodeID string
	output float64
}

func validateConnections(checks []connectionCheck) error {
	for _, check := range checks {
		if !reflect.DeepEqual(check.inputs[check.key], []interface{}{check.nodeID, check.output}) {
			return fmt.Errorf("%s connection is invalid: %w", check.key, errWorkflowConn)
		}
	}
	return nil
}

func boundedInteger(inputs map[string]interface{}, key string, minimum, maximum float64) error {
	if err := boundedNumber(inputs, key, minimum, maximum); err != nil {
		return err
	}
	value := inputs[key].(float64)
	if value != float64(int64(value)) {
		return fmt.Errorf("%s must be an integer: %w", key, errWorkflowField)
	}
	return nil
}
