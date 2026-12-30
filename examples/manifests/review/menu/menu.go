// Package menu holds the Go type of a menu item and the JSON schema that
// go generate writes from that type. It stands in for the package of an app
// that holds the types of its config files.
package menu

import (
	_ "embed"

	"go.jacobcolvin.com/niceyaml/schema"
)

//go:generate go tool go.jacobcolvin.com/x/jsonschema/cmd/gen -type Item -additional-properties -o menu-item.v1.json

var (
	//go:embed menu-item.v1.json
	schemaJSON []byte

	// Schema names the JSON schema of v1, which go generate writes from
	// [Item]. Run go generate after each change to Item, because the
	// schema describes the old type until then.
	Schema = schema.Embedded(schemaJSON)
)

// Item is the Go type of v1, which is the last version of the MenuItem
// kind. The schema requires each field that does not set omitempty, so
// every item must have a price.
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
