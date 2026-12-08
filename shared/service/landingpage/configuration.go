package landingpage

import (
	"context"
	"encoding/json"
)

func ReadConfiguration(ctx context.Context, path string, v any) error {
	content, err := store.GetString(ctx, path)
	if err != nil {
		return err
	}
	err = json.Unmarshal([]byte(content), v)
	if err != nil {
		return err
	}
	return nil
}

func WriteConfiguration(ctx context.Context, path string, v any) error {
	bytes, err := json.MarshalIndent(v, "", "    ")
	if err != nil {
		return err
	}
	err = store.PutString(ctx, path, string(bytes))
	return err
}
