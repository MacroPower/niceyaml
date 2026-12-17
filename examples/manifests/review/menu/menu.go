// Package menu holds the Go type of a menu item, as the config package of
// an app does, and the schema that go generate writes from that type.
package menu

import (
	_ "embed"

	"go.jacobcolvin.com/niceyaml/schema"
)

//go:generate go tool go.jacobcolvin.com/x/jsonschema/cmd/gen -type Item -additional-properties -o menu-item.v1.json

var (
	//go:embed menu-item.v1.json
	schemaJSON []byte

	// Schema names the schema of v1. It comes from [Item], so the schema
	// and the Go type cannot drift apart. Run go generate after a change
	// to Item.
	Schema = schema.Embedded(schemaJSON)
)

// Item is the Go type of v1, the last version of the kind. Its schema
// requires each field without omitempty, so an item needs a price.
type Item struct {
	// Metadata names the item.
	Metadata Metadata `json:"metadata"`
	// Spec holds the settings of the item.
	Spec Spec `json:"spec"`
}

// Metadata names an item of the menu.
type Metadata struct {
	// Name is the name of the item.
	Name string `json:"name"`
}

// Spec holds the settings of an item of the menu.
type Spec struct {
	// Dietary lists the diets that the item fits.
	Dietary []string `json:"dietary,omitempty"`
	// Price is the price of the item in kronor.
	Price int `json:"price"`
}
