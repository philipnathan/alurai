package filerun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"alurai/internal/engine"
	"alurai/internal/flow"
	"alurai/internal/outputjson"
)

// flowJSON preserves validated JSON object values. Numbers are encoded and
// decoded as exact JSON number literals, never coerced through float64.
type flowJSON map[string]any

func (j flowJSON) MarshalJSON() ([]byte, error) {
	if j == nil {
		return []byte("null"), nil
	}
	raw := make(map[string]json.RawMessage, len(j))
	for k, v := range j {
		switch x := v.(type) {
		case string:
			b, err := json.Marshal(x)
			if err != nil {
				return nil, err
			}
			raw[k] = b
		case bool:
			if x {
				raw[k] = json.RawMessage("true")
			} else {
				raw[k] = json.RawMessage("false")
			}
		case outputjson.Number:
			if !outputjson.ValidNumberLiteral(string(x)) {
				return nil, errors.New("invalid JSON number in state")
			}
			raw[k] = json.RawMessage(string(x))
		default:
			return nil, errors.New("unsupported JSON value in state")
		}
	}
	return json.Marshal(raw)
}

func (j *flowJSON) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*j = nil
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return errors.New("JSON state value must be an object")
	}
	out := map[string]any{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := kt.(string)
		if !ok {
			return errors.New("JSON state key must be a string")
		}
		if _, dup := out[key]; dup {
			return errors.New("duplicate JSON state key")
		}
		vt, err := dec.Token()
		if err != nil {
			return err
		}
		switch v := vt.(type) {
		case string:
			out[key] = v
		case bool:
			out[key] = v
		case json.Number:
			lit := v.String()
			if !outputjson.ValidNumberLiteral(lit) {
				return errors.New("invalid JSON number in state")
			}
			out[key] = outputjson.Number(lit)
		default:
			return errors.New("unsupported JSON value in state")
		}
	}
	ct, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := ct.(json.Delim); !ok || delim != '}' {
		return errors.New("invalid JSON state object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing content in JSON state value")
	}
	*j = out
	return nil
}

type humanGateDTO struct {
	StepID    string `json:"step_id"`
	Question  string `json:"question"`
	Round     int    `json:"round"`
	SessionID string `json:"session_id"`
}

type previousOutputRefDTO struct {
	StepID  string `json:"step_id"`
	Attempt int    `json:"attempt"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

type humanDTO struct {
	Feedback          string                `json:"feedback"`
	Round             int                   `json:"round"`
	PreviousOutput    string                `json:"previous_output,omitempty"`
	PreviousOutputRef *previousOutputRefDTO `json:"previous_output_ref,omitempty"`
}

type resumeDTO struct {
	Version          int                     `json:"version"`
	Next             nextActionDTO           `json:"next"`
	StepOutputs      map[string]outputRefDTO `json:"step_outputs"`
	LastOutputStepID string                  `json:"last_output_step_id"`
	Loop             loopDTO                 `json:"loop"`
	Failure          failureDTO              `json:"failure"`
	HumanGate        *humanGateDTO           `json:"human_gate"`
	Human            humanDTO                `json:"human"`
	RouteCounters    map[string][]int        `json:"route_counters"`
	FailureCounters  map[string]int          `json:"failure_counters"`
	Attempts         map[string]int          `json:"attempts"`
}

type nextActionDTO struct {
	Kind      string `json:"kind"`
	StepID    string `json:"step_id,omitempty"`
	GotoID    string `json:"goto_id,omitempty"`
	MaxRounds int    `json:"max_rounds,omitempty"`
}

type outputRefDTO struct {
	Attempt int      `json:"attempt"`
	File    string   `json:"file"`
	SHA256  string   `json:"sha256"`
	Size    int64    `json:"size"`
	JSON    flowJSON `json:"json"`
}

type loopDTO struct {
	From    string   `json:"from"`
	Round   int      `json:"round"`
	Outcome flowJSON `json:"outcome"`
}

type failureDTO struct {
	Step  string `json:"step"`
	Round int    `json:"round"`
	Error string `json:"error"`
}

func resumeToDTO(state engine.ResumeState) resumeDTO {
	dto := resumeDTO{
		Version:          state.Version,
		Next:             nextActionDTO{Kind: state.Next.Kind, StepID: state.Next.StepID, GotoID: state.Next.GotoID, MaxRounds: state.Next.MaxRounds},
		StepOutputs:      map[string]outputRefDTO{},
		LastOutputStepID: state.LastOutputStep,
		Loop:             loopDTO{From: state.Loop.From, Round: state.Loop.Round, Outcome: flowJSON(state.Loop.Outcome)},
		Failure:          failureDTO{Step: state.Failure.Step, Round: state.Failure.Round, Error: state.Failure.Error},
		Human:            humanDTO{Feedback: state.Human.Feedback, Round: state.Human.Round},
		RouteCounters:    map[string][]int{},
		FailureCounters:  map[string]int{},
		Attempts:         map[string]int{},
	}
	if state.HumanPreviousOutput != nil {
		prev := state.HumanPreviousOutput
		dto.Human.PreviousOutputRef = &previousOutputRefDTO{
			StepID:  prev.StepID,
			Attempt: prev.Attempt,
			File:    prev.File,
			SHA256:  prev.SHA256,
			Size:    prev.Size,
		}
	} else {
		dto.Human.PreviousOutput = state.Human.PreviousOutput
	}
	if state.HumanGate != nil {
		dto.HumanGate = &humanGateDTO{
			StepID:    state.HumanGate.StepID,
			Question:  state.HumanGate.Question,
			Round:     state.HumanGate.Round,
			SessionID: state.HumanGate.SessionID,
		}
	}
	if state.StepOutputs != nil {
		for k, ref := range state.StepOutputs {
			dto.StepOutputs[k] = outputRefDTO{
				Attempt: ref.Attempt,
				File:    ref.File,
				SHA256:  ref.SHA256,
				Size:    ref.Size,
				JSON:    flowJSON(ref.JSON),
			}
		}
	}
	if state.RouteCounters != nil {
		for k, counter := range state.RouteCounters {
			dto.RouteCounters[k] = append([]int(nil), counter...)
		}
	}
	if state.FailureCounters != nil {
		for k, v := range state.FailureCounters {
			dto.FailureCounters[k] = v
		}
	}
	if state.Attempts != nil {
		for k, v := range state.Attempts {
			dto.Attempts[k] = v
		}
	}
	return dto
}

func resumeFromDTO(dto resumeDTO) (engine.ResumeState, error) {
	state := engine.ResumeState{
		Version:         dto.Version,
		Next:            engine.NextAction{Kind: dto.Next.Kind, StepID: dto.Next.StepID, GotoID: dto.Next.GotoID, MaxRounds: dto.Next.MaxRounds},
		StepOutputs:     map[string]engine.OutputRef{},
		LastOutputStep:  dto.LastOutputStepID,
		Loop:            flow.LoopContext{From: dto.Loop.From, Round: dto.Loop.Round, Outcome: flow.JSONObject(dto.Loop.Outcome)},
		Failure:         flow.FailureContext{Step: dto.Failure.Step, Round: dto.Failure.Round, Error: dto.Failure.Error},
		Human:           flow.HumanContext{Feedback: dto.Human.Feedback, Round: dto.Human.Round, PreviousOutput: dto.Human.PreviousOutput},
		RouteCounters:   map[string][]int{},
		FailureCounters: map[string]int{},
		Attempts:        map[string]int{},
	}
	if dto.Human.PreviousOutputRef != nil {
		prev := dto.Human.PreviousOutputRef
		state.HumanPreviousOutput = &engine.PreviousOutputRef{
			StepID:  prev.StepID,
			Attempt: prev.Attempt,
			File:    prev.File,
			SHA256:  prev.SHA256,
			Size:    prev.Size,
		}
	}
	if dto.HumanGate != nil {
		state.HumanGate = &engine.HumanGateState{
			StepID:    dto.HumanGate.StepID,
			Question:  dto.HumanGate.Question,
			Round:     dto.HumanGate.Round,
			SessionID: dto.HumanGate.SessionID,
		}
	}
	if state.Loop.Outcome == nil {
		state.Loop.Outcome = flow.JSONObject{}
	}
	for k, ref := range dto.StepOutputs {
		out := engine.OutputRef{
			Attempt: ref.Attempt,
			File:    ref.File,
			SHA256:  ref.SHA256,
			Size:    ref.Size,
		}
		if ref.JSON != nil {
			out.JSON = flow.JSONObject(ref.JSON)
		}
		state.StepOutputs[k] = out
	}
	for k, counter := range dto.RouteCounters {
		state.RouteCounters[k] = append([]int(nil), counter...)
	}
	for k, v := range dto.FailureCounters {
		state.FailureCounters[k] = v
	}
	for k, v := range dto.Attempts {
		state.Attempts[k] = v
	}
	if dto.Version != 1 {
		return state, fmt.Errorf("unsupported resume state version %d", dto.Version)
	}
	return state, nil
}
