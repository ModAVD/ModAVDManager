package hostlaunch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// SavePicture writes a new file and never over another one: "name.png", then "name (2).png" and so on.
func SavePicture(dir, name string, data []byte) (string, error) {
	for n := 1; ; n++ {
		file := name + ".png"
		if n > 1 {
			file = fmt.Sprintf("%s (%d).png", name, n)
		}
		path := filepath.Join(dir, file)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) && n < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			os.Remove(path)
			return "", err
		}
		return file, nil
	}
}
