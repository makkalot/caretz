# Convert the literal/exact and trailing-wildcard Bash rules in settings.json.
def rule:
  . as $original
  | first(capture("^Bash\\((?<command>[A-Za-z0-9._/ -]+?)(?<suffix>:\\*| \\*)?\\)$"), error("Unsupported Claude permission: " + $original))
  | if .suffix then "command(" + .command + ")"
    else "command(regex:^" + (.command | gsub("(?<c>[.])"; "\\" + .c)) + "$)" end;

{permissions: (.permissions | map_values(map(rule)))}
