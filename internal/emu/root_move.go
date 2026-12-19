package emu

type RootMovePreparation struct {
	Source  string   `json:"source"`
	Target  string   `json:"target"`
	Backups []string `json:"backups"`
}
