package actioncache

import (
	"bytes"
	"encoding/json"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// format names the record: its type and its version.
const format = "action/v1"

// record is the JSON of a result. The fields are in alphabetical order, which is
// the order they are written in.
type record struct {
	Format  string `json:"format"`
	Outputs string `json:"outputs"`
}

// encode writes a result as a record, in one canonical form.
func encode(r Result) ([]byte, error) {
	if err := checkOutputs(r.Outputs); err != nil {
		return nil, err
	}
	data, _ := json.Marshal(record{Format: format, Outputs: r.Outputs.String()}) // two strings: it cannot fail
	return append(data, '\n'), nil
}

// decode reads a record. A record in another format (a version this one does not
// know) is ErrNotFound; one that is not what its format says is an error.
func decode(data []byte) (Result, error) {
	var probe struct {
		Format string `json:"format"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return Result{}, merrors.Wrap(err, merrors.WithMessage("the record is not a JSON object with a string format"))
	}
	if probe.Format != format {
		return Result{}, merrors.Wrap(ErrNotFound, merrors.WithMessagef("the record has the format %q, not %q", probe.Format, format))
	}
	var rec record
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return Result{}, merrors.Wrap(err, merrors.WithMessage("the record is not a valid "+format))
	}
	outputs, err := key.Parse(rec.Outputs)
	if err != nil {
		return Result{}, merrors.Wrap(err, merrors.WithMessage("the record has invalid outputs"))
	}
	if err := checkOutputs(outputs); err != nil {
		return Result{}, err
	}
	return Result{Outputs: outputs}, nil
}

// checkOutputs checks that k can be the key of a fileset.
func checkOutputs(k key.Key) error {
	if !k.Valid() || !k.Mode.IsFileset() {
		return merrors.Errorf("the outputs must be the key of a fileset, got %s", k)
	}
	return nil
}
