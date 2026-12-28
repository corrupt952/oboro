-- Feeds many chunks to reference Lua's load() without executing them.
-- Input: repeated "<len>\n<src>". Output: repeated "<len>\n<err>" (or "-1\n" on success).
-- Calling load inside pcall avoids the traceback added by the CLI.
while true do
  local head = io.read("L")
  if not head then break end
  local n = tonumber(head)
  local src = n == 0 and "" or io.read(n)
  local _, f, err = pcall(load, src, "=x", "t")
  if f then io.write("-1\n") else io.write(#err, "\n", err) end
end
