package model

import "gorm.io/gorm"

type BackupSnapshot struct {
	gorm.Model
	Managed      string `json:"-"` // Snapshots created by this scheduler, newest first.
	Name         string `json:"name"`
	Interval     int    `json:"interval"`
	MaxSnapshots int    `json:"maxSnapshots"`
	Enable       int    `json:"enable"`
	IsCSave      int    `json:"isCSave"`
}
