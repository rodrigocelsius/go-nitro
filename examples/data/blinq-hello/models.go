package main

import nitro "github.com/rodrigocelsius/go-nitro/v3"

//nitro:table=hellos
type Hello struct {
	nitro.Model
	Message string `json:"message" db:"message" validate:"required,min=1"`
}
