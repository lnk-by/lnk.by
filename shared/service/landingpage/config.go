package landingpage

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// Config is the editable page data (texts, colors, image URLs, …) stored as a JSONB column.
// It is the source of truth the editor reads and writes; the served page is a baked static
// HTML generated from it. Value/Scan let pgx round-trip it to the jsonb column.
type Config map[string]any

func (c Config) Value() (driver.Value, error) {
	if c == nil {
		return "{}", nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("marshalling page config: %w", err)
	}
	return string(b), nil
}

func (c *Config) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*c = Config{}
	case []byte:
		if len(v) == 0 {
			*c = Config{}
			return nil
		}
		return json.Unmarshal(v, c)
	case string:
		if v == "" {
			*c = Config{}
			return nil
		}
		return json.Unmarshal([]byte(v), c)
	default:
		return fmt.Errorf("cannot scan %T into landingpage.Config", src)
	}
	return nil
}
