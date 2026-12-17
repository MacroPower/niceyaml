package yamlmigrate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
)

func TestDefaultKeyMap(t *testing.T) {
	t.Parallel()

	km := yamlmigrate.DefaultKeyMap()
	assert.True(t, km.Accept.Enabled())
	assert.True(t, km.Skip.Enabled())
	assert.True(t, km.Undo.Enabled())
	assert.True(t, km.Places.Enabled())
	assert.True(t, km.Close.Enabled())
	assert.True(t, km.Up.Enabled())
	assert.True(t, km.Down.Enabled())
	assert.True(t, km.Toggle.Enabled())
	assert.True(t, km.AllOn.Enabled())
	assert.True(t, km.ToggleViewMode.Enabled())
}
