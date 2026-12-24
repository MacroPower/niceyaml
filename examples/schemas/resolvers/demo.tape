Set Theme "OneDark"
Set Shell "bash"
Set Padding 20
Set FontSize 16
Set FontFamily "Fira Code"
Set LetterSpacing 2
# A cursor that does not blink keeps the screenshot the same on each run.
Set CursorBlink false
Set Columns 90

# Rows holds the command, each row of its output, and the prompt after it.
Set Rows 35

Type "go run ./examples/schemas/resolvers" Sleep 500ms Enter
Wait
Sleep 500ms

Screenshot examples/schemas/resolvers/demo.png
