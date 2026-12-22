package chat

import (
	"encoding/json"
	"fmt"
)

// Intent declares the purpose of a tool call. It does not grant permissions.
type Intent string

const (
	Discovery    Intent = "discovery"
	Execution    Intent = "execution"
	Verification Intent = "verification"
)

// IntentProperty is the shared JSON Schema property for tool arguments.
const IntentProperty = `"intent": {
      "type": "string",
      "enum": ["` + string(Discovery) + `", "` + string(Execution) + `", "` + string(Verification) + `"],
      "description": "The purpose of this call: discovery inspects or gathers information, execution carries out the task, and verification checks results."
    }`

// Validate rejects undeclared and unknown intents before a tool runs.
func (i Intent) Validate() error {
	switch i {
	case Discovery, Execution, Verification:
		return nil
	case "":
		return fmt.Errorf("missing intent; reissue the call with intent %q, %q, or %q", Discovery, Execution, Verification)
	default:
		return fmt.Errorf("unknown intent %q; reissue the call with intent %q, %q, or %q", i, Discovery, Execution, Verification)
	}
}

// Intent returns the call's declared intent for display, or empty if invalid.
func (c FunctionCall) Intent() Intent {
	var args struct {
		Intent Intent `json:"intent"`
	}
	if json.Unmarshal([]byte(c.Arguments), &args) != nil || args.Intent.Validate() != nil {
		return ""
	}
	return args.Intent
}
