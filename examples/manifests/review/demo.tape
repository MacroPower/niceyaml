Output examples/manifests/review/demo.gif

Set Theme "OneDark"
Set Shell "bash"
Set Padding 20
Set FontSize 24
Set FontFamily "Fira Code"
Set LetterSpacing 2
Set Columns 98
Set Rows 30

# The recording starts when the walkthrough shows its first step.
Hide
  Type "go run ./examples/manifests/review" Enter
  Wait+Screen /y accept/
Show

# Read the first step, then accept each edit of the first item.
Sleep 2.5
Type "y"
Sleep 2
Type "y"
Sleep 2
Type "y"

# Accept each edit of the second item, which does not have a color.
Sleep 1.5
Type "y"
Sleep 1.5
Type "y"

# Accept the first two edits of the third item, then skip the removal of
# its color.
Sleep 1.5
Type "y"
Sleep 1.5
Type "y"
Sleep 2
Type "n"

# The plan blocks the file, because the Go type of v1 does not
# declare the color.
Sleep 4

# Undo the skip and accept the removal.
Type "u"
Sleep 1.5
Type "y"

# The summary shows the diff of each file.
Sleep 2.5
Down
Sleep 2.5

Hide
  Type "q"
