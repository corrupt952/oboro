local allowed = { clear = true, primary = true, secondary = true }

norm {
  id = "no-hardcoded-color",
  description = "Use design-system color tokens instead of hardcoded colors",
  setup = function(options)
    local types = {}
    for _, name in ipairs(options.types) do
      types[name] = true
    end
    return { types = types }
  end,
  check = function(file, state)
    local found = false
    for name in pairs(state.types) do
      if file.text:find(name, 1, true) then
        found = true
        break
      end
    end
    if not found then return end

    for _, expr in ipairs(file:exprs("member")) do
      local base = expr.base
      if base.kind == "ref" and state.types[base.name] and not allowed[expr.member] then
        file:report {
          node = expr,
          message = ("Use a design-system color token instead of `%s.%s`."):format(base.name, expr.member),
        }
      end
    end
  end,
}
