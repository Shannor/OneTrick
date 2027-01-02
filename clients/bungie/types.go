package bungie

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// FlexibleMembershipID accepts Bungie int64 membership IDs encoded as either
// a JSON string or a JSON integer.
type FlexibleMembershipID string

func (id *FlexibleMembershipID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*id = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*id = FlexibleMembershipID(s)
		return nil
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid membership id %s: must be a JSON string or int64", string(trimmed))
	}
	*id = FlexibleMembershipID(strconv.FormatInt(n, 10))
	return nil
}

func (id FlexibleMembershipID) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(id))
}
