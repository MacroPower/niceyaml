Set Theme "OneDark"
Set Shell "bash"
Set Padding 20
Set FontSize 16
Set FontFamily "Fira Code"
Set LetterSpacing 2
# A cursor that does not blink keeps the screenshot the same on each run.
Set CursorBlink false
Set Columns 102

# Rows holds the command, each row of its output, and the prompt after it.
Set Rows 57

Type "go run ./examples/manifests/migrate" Sleep 500ms Enter
Wait
Sleep 500ms

Screenshot examples/manifests/migrate/demo.png
