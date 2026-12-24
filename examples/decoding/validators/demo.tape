Set Theme "OneDark"
Set Shell "bash"
Set Padding 20
Set FontSize 16
Set FontFamily "Fira Code"
Set LetterSpacing 2
# A cursor that does not blink keeps the screenshot the same on each run.
Set CursorBlink false
Set Columns 80

# Rows holds the command, each row of its output, and the prompt after it.
Set Rows 40

Type "go run ./examples/decoding/validators" Sleep 500ms Enter
Wait
Sleep 500ms

Screenshot examples/decoding/validators/demo.png
