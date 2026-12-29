package cli

import (
	"os"
)

// ReadJSONFromFileOrString reads JSON from either a file path or inline string.
// If the input is a valid file path, it reads the file contents.
// Otherwise, it treats the input as inline JSON string.
func ReadJSONFromFileOrString(input string) (string, error) {
	// Check if input is a file path
	if fileInfo, err := os.Stat(input); err == nil && !fileInfo.IsDir() {
		// It's a file, read it
		contents, err := os.ReadFile(input)
		if err != nil {
			return "", err
		}
		return string(contents), nil
	}
	// Not a file, treat as inline JSON
	return input, nil
}

// ReadJSONBytesFromFileOrString reads JSON from either a file path or inline string and returns bytes.
// If the input is a valid file path, it reads the file contents.
// Otherwise, it treats the input as inline JSON string.
func ReadJSONBytesFromFileOrString(input string) ([]byte, error) {
	jsonStr, err := ReadJSONFromFileOrString(input)
	if err != nil {
		return nil, err
	}
	return []byte(jsonStr), nil
}
