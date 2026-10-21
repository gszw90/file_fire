package model

type User struct {
	Base
	CredentialHash string
	Nickname       string
	DeviceHash     string `gorm:"serializer:nullstr"`
}
