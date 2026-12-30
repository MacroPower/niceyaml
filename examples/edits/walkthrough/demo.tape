Output examples/edits/walkthrough/demo.gif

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
  Type "go run ./examples/edits/walkthrough" Enter
  Wait+Screen /y accept/
Show

# Read the first step, then accept the rename of every place.
Sleep 2.5
Type "y"

# Open the places of the second step and walk down the list. The diff
# follows the selection.
Sleep 2
Enter
Sleep 1
Down@600ms 3
Sleep 1.5

# Turn one place off, look at the diff without its edit, and turn the
# place on again.
Up
Sleep 600ms
Space
Sleep 1.5
Space
Sleep 1
Type "y"

# Accept the new currency key.
Sleep 2
Type "y"

# Look at the move in the side-by-side view, skip it, undo the skip, and
# accept the move.
Sleep 1.5
Type@600ms "vv"
Sleep 2
Type "v"
Sleep 600ms
Type "n"
Sleep 1.2
Type "u"
Sleep 1.2
Type "y"

# Accept the removal and the new version.
Sleep 2
Type "y"
Sleep 1.5
Type "y"

# The summary shows the diff of the whole migration.
Sleep 2
Down@150ms 12
Sleep 2.5

Hide
  Type "q"
