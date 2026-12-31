package yamlencode

import (
	"context"
	"reflect"
	"sync"

	"github.com/goccy/go-yaml"
)

// These types are aliases of go-yaml's types, and this file also gives
// names to the go-yaml constants and variables that belong to them. A type
// that implements a marshaler interface of go-yaml thus encodes itself
// through the copy. A MapSlice that go-yaml's decoder or the decoder copy
// returns encodes as a mapping. Code that names a type of go-yaml works with
// the copy too.
type (
	CommentMap      = yaml.CommentMap
	Comment         = yaml.Comment
	CommentPosition = yaml.CommentPosition
	Path            = yaml.Path
	MapSlice        = yaml.MapSlice
	MapItem         = yaml.MapItem

	BytesMarshaler            = yaml.BytesMarshaler
	BytesMarshalerContext     = yaml.BytesMarshalerContext
	InterfaceMarshaler        = yaml.InterfaceMarshaler
	InterfaceMarshalerContext = yaml.InterfaceMarshalerContext

	BytesUnmarshaler            = yaml.BytesUnmarshaler
	BytesUnmarshalerContext     = yaml.BytesUnmarshalerContext
	InterfaceUnmarshaler        = yaml.InterfaceUnmarshaler
	InterfaceUnmarshalerContext = yaml.InterfaceUnmarshalerContext
	NodeUnmarshaler             = yaml.NodeUnmarshaler
	NodeUnmarshalerContext      = yaml.NodeUnmarshalerContext
)

const (
	CommentHeadPosition = yaml.CommentHeadPosition
	CommentLinePosition = yaml.CommentLinePosition
	CommentFootPosition = yaml.CommentFootPosition
)

var (
	PathString = yaml.PathString

	ErrUnknownCommentPositionType  = yaml.ErrUnknownCommentPositionType
	ErrUnsupportedHeadPositionType = yaml.ErrUnsupportedHeadPositionType
	ErrUnsupportedLinePositionType = yaml.ErrUnsupportedLinePositionType
	ErrUnsupportedFootPositionType = yaml.ErrUnsupportedFootPositionType
)

// Go-yaml keeps the functions of yaml.RegisterCustomMarshaler in
// unexported package state, which the copy cannot read. The copy reads
// this registry of its own instead. Nothing adds to it, so an encode
// of the copy does not call any function of yaml.RegisterCustomMarshaler.
var (
	globalCustomMarshalerMu  sync.Mutex
	globalCustomMarshalerMap = map[reflect.Type]func(context.Context, interface{}) ([]byte, error){}
)
