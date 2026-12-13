package model

import "time"

// Node Docker 节点元数据(含 GPU 资源声明)
type Node struct {
	ID           int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name         string    `gorm:"uniqueIndex;size:64" json:"name"`
	Host         string    `gorm:"size:128" json:"host"`
	DockerApiUrl string    `gorm:"size:256" json:"docker_api_url"` // tcp://host:2375 / unix:///var/run/docker.sock
	Status       string    `gorm:"size:32;default:unknown" json:"status"`
	Description  string    `gorm:"size:256" json:"description"`
	GPUModel     string    `gorm:"column:gpu_model;size:64" json:"gpu_model"`
	GPUCount     int       `gorm:"column:gpu_count;not null;default:0" json:"gpu_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (Node) TableName() string { return "nodes" }
