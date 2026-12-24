package process

// BuiltinTool describes one native tool the loader admits for a version, with the tool-body fields it requires and forbids.
type BuiltinTool struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Versions     []int    `json:"versions"`
	OperatorOnly bool     `json:"operatorOnly"`
	NeedsCaller  bool     `json:"needsCaller"`
	Effectful    bool     `json:"effectful"`
	Required     []string `json:"required"`
	Forbidden    []string `json:"forbidden"`
	Schema       *Schema  `json:"schema,omitempty"`
}

// AskTool is the native ask builtin contract every authored ask tool must match.
func AskTool() Tool {
	return Tool{Version: 2, Name: "ask", Description: "Ask the authenticated caller to clarify a task; answers grant no effect authority", Builtin: "ask", Schema: objectSchema(map[string]Schema{"question": {Type: "string"}}, "question")}
}

// BuiltinTools lists the native tool names the loader admits, in a stable order.
func BuiltinTools() []BuiltinTool {
	ask := AskTool().Schema
	tools := []BuiltinTool{
		{Name: "read_node", Description: "Read one memory node by id.", Versions: []int{1, 2}},
		{Name: "recall", Description: "Recall relevant memory for a query.", Versions: []int{1, 2}},
		{Name: "select", Description: "Select explicitly supplied data.", Versions: []int{1, 2}},
		{Name: "execute_selected_tool", Description: "Execute the preceding judgement's validated tool selection.", Versions: []int{1, 2}},
		{Name: "recall_bounded", Description: "Recall relevant memory within a retained byte bound.", Versions: []int{2}},
		{Name: "graphList", Description: "Read complete scoped graph rows within an authored maximum.", Versions: []int{2}},
		{Name: "graphApply", Description: "Apply a scoped deterministic graph plan with confirmed readback.", Versions: []int{2}, Effectful: true, Required: []string{"graphWrite"}},
		{Name: "memorize", Description: "Write a memory node under the authored root and anchor.", Versions: []int{2}, Effectful: true},
		{Name: "ask", Description: "Ask the authenticated caller to clarify a task.", Versions: []int{2}, NeedsCaller: true, Schema: &ask},
		{Name: "outbound_record", Description: "Send one record to the administrator-pinned receiver.", Versions: []int{2}, OperatorOnly: true, NeedsCaller: true, Effectful: true},
		{Name: "find_process", Description: "Discover reusable processes inside the operator scope.", Versions: []int{2}, OperatorOnly: true},
		{Name: "publish_process", Description: "Publish a proposed process inside the operator scope.", Versions: []int{2}, OperatorOnly: true},
		{Name: "call_process", Description: "Run a pinned process inside the operator scope.", Versions: []int{2}, OperatorOnly: true},
	}
	for i := range tools {
		tools[i].Required, tools[i].Forbidden = []string{}, []string{"memory", "graphWrite", "graphRead", "code"}
		if tools[i].Name == "graphList" {
			tools[i].Required, tools[i].Forbidden = []string{"graphRead"}, []string{"memory", "graphWrite", "code"}
		}
		if tools[i].Name == "graphApply" {
			tools[i].Required, tools[i].Forbidden = []string{"graphWrite"}, []string{"memory", "graphRead", "code"}
		}
		if tools[i].Name == "memorize" {
			tools[i].Required, tools[i].Forbidden = []string{"memory"}, []string{"graphWrite", "graphRead", "code"}
		}
	}
	return tools
}
