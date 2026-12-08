package server

import "encoding/json"

// toMap converts a struct to its JSON object form (for map-shaped stores
// and responses that add keys).
func toMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(raw, &m)
}

// fromMap decodes a JSON-shaped map (request body, stored row) into v.
func fromMap(m map[string]any, v any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
