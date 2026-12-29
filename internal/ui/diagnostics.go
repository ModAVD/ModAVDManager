package ui

import (
	"context"
	"encoding/json"
	"reflect"

	"modavd/internal/components"
	"modavd/internal/framegen"
)

type DiagComponent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Build     string `json:"build,omitempty"`
	Installed bool   `json:"installed"`
	Optional  bool   `json:"optional"`
	LocalSDK  bool   `json:"local_sdk"`
}

type DiagComponentsResult struct {
	Root string `json:"root"`
	// Engine: the engine this component list is for; absent means the classic
	// engine (GET /api/components?engine=next).
	Engine     string          `json:"engine,omitempty"`
	Components []DiagComponent `json:"components"`
	// PlayStore is the optional Google Play Store's five files in detail (Components ends with its summary item,
	// id play-store).
	PlayStore components.PlayStoreStatus `json:"play_store"`
	// KernelSU is the optional KernelSU component's five files in detail.
	KernelSU components.KernelSUStatus `json:"kernelsu"`
	// FrameGen: the runtimes of the frame generation test, and whether the window program has it.
	FrameGen components.FrameGenStatus `json:"frame_generation"`
}

type DiagLicenseResult struct {
	Text   string `json:"license"`
	Source string `json:"license_source"`
	SHA256 string `json:"license_sha256"`
}

type DiagProgress struct {
	Stage     string  `json:"stage"`
	Name      string  `json:"name,omitempty"`
	Message   string  `json:"message"`
	Done      int64   `json:"done"`
	Total     int64   `json:"total"`
	Speed     float64 `json:"speed"`
	Remaining float64 `json:"remaining"`
}

type DiagFetchComponent struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Installed  bool   `json:"installed"`
	Downloaded bool   `json:"downloaded"`
	Skipped    bool   `json:"skipped"`
	SetAside   string `json:"set_aside"`
}

type DiagFetchResult struct {
	Root          string               `json:"root"`
	License       string               `json:"license"`
	LicenseSource string               `json:"license_source"`
	Components    []DiagFetchComponent `json:"components"`
	Downloads     []string             `json:"downloads"`
}

// A present selection must be an array of numbers. encoding/json otherwise treats
// null as an omitted selection or, inside []int, as instance zero.
type collectIndices []int

func (indices *collectIndices) UnmarshalJSON(b []byte) error {
	var values []*int
	if err := json.Unmarshal(b, &values); err != nil {
		return err
	}
	if values == nil {
		return &json.UnmarshalTypeError{Value: "null", Type: reflect.TypeFor[[]int](), Field: "instances"}
	}
	result := make(collectIndices, 0, len(values))
	for _, value := range values {
		if value == nil {
			return &json.UnmarshalTypeError{Value: "null", Type: reflect.TypeFor[int](), Field: "instances"}
		}
		result = append(result, *value)
	}
	*indices = result
	return nil
}

type DiagCollectOptions struct {
	Instances collectIndices `json:"instances,omitzero"`
	OutDir    string         `json:"out_dir"`
	StageDir  string         `json:"stage_dir"`
	KeepStage bool           `json:"keep_stage"`
	// BugReport requests a full system report for each selected running instance (Windows only).
	BugReport bool `json:"bug_report,omitzero"`
}

type DiagSectionResult struct {
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
}

type DiagCollectResult struct {
	ZipPath     string              `json:"zip_path"`
	Folder      string              `json:"folder,omitempty"` // report.CollectResult.Folder
	ZipBytes    int64               `json:"zip_bytes"`
	ZipSize     string              `json:"zip_size"`
	Entries     []string            `json:"entries"`
	Stage       string              `json:"stage"`
	StageKept   bool                `json:"stage_kept"`
	StageError  string              `json:"stage_error"`
	Problems    []string            `json:"problems"`
	MasFound    bool                `json:"mas_found"`
	Summary     string              `json:"summary"`
	PrivacyNote string              `json:"privacy_note"`
	Errors      []string            `json:"errors,omitempty"`
	Sections    []DiagSectionResult `json:"sections,omitempty"`
}

type diagBackend interface {
	Components(context.Context) (*DiagComponentsResult, error)
	License(context.Context, components.SourceSettings) (*DiagLicenseResult, error)
	// Fetch: accept, then playStore (also the optional Google Play Store, components.Options.PlayStore), then
	// engineNext (the new engine's component table, components.Options.EngineNext)
	Fetch(context.Context, bool, bool, bool, components.SourceSettings, string, func(DiagProgress)) (*DiagFetchResult, error)
	Collect(context.Context, DiagCollectOptions, func(DiagProgress)) (*DiagCollectResult, error)
	ReportConfig(context.Context) (string, error)
	// ImportPlayStore is components.ImportPlayStore on the root (the files the page uploaded).
	ImportPlayStore(context.Context, []components.ImportFile, func(DiagProgress)) (*components.PlayStoreImportResult, error)
	// ImportKernelSU is components.ImportKernelSU on the root (the files the page uploaded).
	FetchKernelSU(context.Context, func(DiagProgress)) (*components.KernelSUImportResult, error)
	ImportKernelSU(context.Context, []components.ImportFile, func(DiagProgress)) (*components.KernelSUImportResult, error)
	// FetchFrameGen: the runtime, and the SHA-256 of its terms as the user agreed to them.
	FetchFrameGen(ctx context.Context, id, licenseSHA256 string, progress func(DiagProgress)) (*components.FrameGenResult, error)
	FrameGenLicense(ctx context.Context, id string) (string, error)
	RemoveFrameGen(id string) error
	// FrameGenCapabilities: what the graphics cards can do with the downloaded runtimes, by runtime. Takes seconds.
	FrameGenCapabilities(context.Context) (map[string]framegen.Capability, error)
}
