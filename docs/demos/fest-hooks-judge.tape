# fest hooks judge — choose an approval judge, try it, save it
#
# Needs a running Obey with qwen3:8b, and FEST_VHS_CAMP set to a camp that has
# no judge yet. Record from a plain terminal: the command refuses to run inside
# an agent session.
#   FEST_VHS_CAMP=/path/to/camp vhs docs/demos/fest-hooks-judge.tape

Output docs/demos/fest-hooks-judge.gif

Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1200
Set Height 440
Set Padding 22
Set Framerate 24
Set TypingSpeed 55ms
Set Theme {"name":"Obedience Corp","background":"#0D0D11","foreground":"#F8F8F2","selection":"#3A2418","cursor":"#F2721C","black":"#0D0D11","red":"#FF5F57","green":"#50FA7B","yellow":"#FEBC2E","blue":"#4DA3FF","magenta":"#B388FF","cyan":"#66D9EF","white":"#F8F8F2","brightBlack":"#A1A1AA","brightRed":"#FF5F57","brightGreen":"#50FA7B","brightYellow":"#FEBC2E","brightBlue":"#60A5FA","brightMagenta":"#D8B4FE","brightCyan":"#67E8F9","brightWhite":"#FFFFFF"}

Hide
Type "unset NO_COLOR CI; export PATH=$PWD/docs/demos/fixtures/fest-hooks-judge:$PWD/bin:$PATH" Enter
Type `export PS1='> '; cd $FEST_VHS_CAMP; clear` Enter
Sleep 1s
Show

Type "fest hooks judge" Sleep 400ms Enter
Sleep 3s
Enter
Sleep 2500ms
Enter
Wait+Screen@120s /Saved to/
Sleep 4s
Type "fest hooks list" Sleep 400ms Enter
Sleep 3500ms
