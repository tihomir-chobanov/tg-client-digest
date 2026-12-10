package domain

import "time"

type Role string

const (
	RoleEmployee Role = "employee"
	RoleManager  Role = "manager"
)

type Employee struct {
	ID          int64
	FullName    string
	Role        Role
	TGChatID    *int64
	FolderName  string
	SessionPath string
	IsActive    bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}