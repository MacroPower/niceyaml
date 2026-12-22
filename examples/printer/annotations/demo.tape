Set Theme "OneDark"
Set Shell "bash"
Set Padding 20
Set FontSize 16
Set FontFamily "Fira Code"
# A cursor that does not blink keeps the screenshot the same on each run.
Set CursorBlink false
Set Columns 80

# Rows holds the command, each row of its output, and the prompt after it.
Set Rows 46

Type "go run ./examples/printer/annotations" Sleep 500ms Enter
Wait
Sleep 500ms

# vhs saves the screenshot with the next frame that it captures, so the tape
# must not end here.
Screenshot examples/printer/annotations/demo.png
Sleep 500ms
