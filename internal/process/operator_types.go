package process

import (
	"context"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type RegistryNode struct {
	loop.Anchor
	OwnerID int64
	Status  string
	Access  int
}

type OperatorStore interface {
	Graph
	OperatorRealm() string
	OperatorPrincipal(context.Context) (int64, error)
	Publisher
	TextPublisher
	OperatorNode(context.Context, int64) (RegistryNode, bool, error)
	FindCapabilities(context.Context, string, int64, []string, int) ([]RegistryNode, error)
	TaskRecords(context.Context, string, int64, int64, int, ...string) ([]RegistryNode, error)
	NamedRecords(context.Context, string, string, int64, string) ([]RegistryNode, error)
	ToolRegistrations(context.Context, int64) ([]RegistryNode, error)
	CreateTaskNode(context.Context, string, string, int64, int) (int64, error)
	SetTaskStatus(context.Context, int64, string) error
}

type OperatorProfile struct {
	SourceRelease     ArtifactOrigin      `json:"sourceRelease"`
	LocalManifest     Member              `json:"localManifest"`
	DocumentationRoot int64               `json:"documentationRoot"`
	Realm             string              `json:"realm"`
	PrincipalID       int64               `json:"principalId"`
	DefinitionRoot    int64               `json:"definitionRoot"`
	RegistryRoot      int64               `json:"registryRoot"`
	ControlRoot       int64               `json:"controlRoot"`
	DataRoots         []int64             `json:"dataRoots"`
	ReadOnly          []Member            `json:"readOnly"`
	Operator          Member              `json:"operator"`
	Generator         Member              `json:"generator"`
	ToolGenerator     Member              `json:"toolGenerator,omitzero"`
	Catalogue         []Tool              `json:"catalogue"`
	Outbound          *OutboundProfile    `json:"outbound,omitempty"`
	Snippets          []Member            `json:"snippets"`
	Documentation     []HandbookBinding   `json:"documentation"`
	Model             string              `json:"model"`
	Thinking          completion.Thinking `json:"thinking"`
}

type FeedbackEvidence struct {
	Accepted bool   `json:"accepted"`
	Comment  string `json:"comment"`
}

type Capability struct {
	Feedback        []FeedbackEvidence     `json:"feedback,omitempty"`
	ContractVersion int                    `json:"contractVersion"`
	Process         Identity               `json:"process"`
	TaskClass       string                 `json:"taskClass"`
	Applicability   string                 `json:"applicability"`
	Exclusions      string                 `json:"exclusions"`
	Examples        []string               `json:"examples"`
	Parameters      map[string]string      `json:"parameters"`
	Inputs          map[string]Declaration `json:"inputs"`
	Outputs         map[string]Declaration `json:"outputs"`
	Tools           []string               `json:"tools"`
	Effects         []string               `json:"effects"`
	Generator       Member                 `json:"generator"`
	CatalogueHash   string                 `json:"catalogueHash"`
	Previous        int64                  `json:"previous,omitempty"`
	DescriptorID    int64                  `json:"descriptorId,omitempty"`
	DescriptorHash  string                 `json:"descriptorHash,omitempty"`
}

type Proposal struct {
	Outcome       string            `json:"outcome"`
	Explanation   string            `json:"explanation"`
	TaskClass     string            `json:"taskClass"`
	Applicability string            `json:"applicability"`
	Exclusions    string            `json:"exclusions"`
	Examples      []string          `json:"examples"`
	Parameters    map[string]string `json:"parameters"`
	Blueprint     *Blueprint        `json:"blueprint,omitempty"`
}

type TaskRequest struct {
	Task       string         `json:"task"`
	Parameters map[string]any `json:"parameters"`
}

type TaskResponse struct {
	Repair      map[string]any      `json:"repair,omitempty"`
	RunID       int64               `json:"runId,omitempty"`
	Outcome     string              `json:"outcome"`
	Answer      string              `json:"answer,omitempty"`
	Explanation string              `json:"explanation,omitempty"`
	Process     *Identity           `json:"process,omitempty"`
	Generated   bool                `json:"generated"`
	Usage       TaskUsage           `json:"usage"`
	ElapsedMS   int64               `json:"elapsedMs"`
	Feedback    string              `json:"feedback,omitempty"`
	Error       *Error              `json:"error,omitempty"`
	Outbound    *OutboundState      `json:"outbound,omitempty"`
	Model       string              `json:"model"`
	Thinking    completion.Thinking `json:"thinking"`
}

type FeedbackRequest struct {
	RunID    int64  `json:"runId"`
	Accepted *bool  `json:"accepted"`
	Comment  string `json:"comment,omitempty"`
}

type taskReceipt struct {
	Grounding      *groundingRecord `json:"grounding,omitempty"`
	Repair         map[string]any   `json:"repair,omitempty"`
	RunID          string           `json:"runId"`
	Principal      int64            `json:"principal"`
	Process        *Identity        `json:"process,omitempty"`
	DescriptorID   int64            `json:"descriptorId,omitempty"`
	DescriptorHash string           `json:"descriptorHash,omitempty"`
	Generated      bool             `json:"generated"`
	Outcome        string           `json:"outcome"`
	RequestHash    string           `json:"requestHash"`
	AnswerHash     string           `json:"answerHash"`
	Usage          TaskUsage        `json:"usage"`
	ElapsedMS      int64            `json:"elapsedMs"`
	Failures       []taskFailure    `json:"failures,omitempty"`
	CodeTools      []taskCodeTool   `json:"codeTools,omitempty"`
	Outbound       *OutboundState   `json:"outbound,omitempty"`
}

type Operator struct {
	grounded            bool
	contractVersion     int
	toolGeneratorLimits Definition
	Engine              *Engine
	Store               OperatorStore
	Profile             OperatorProfile
	gate                chan struct{}
	tokenDigest         [32]byte
	sender              *outboundSender
	realSender          *outboundSender
	approverDigest      [32]byte
	channel             approver
}

func DecodeOperatorJSON(body []byte, value any) error { return decode(string(body), value) }
