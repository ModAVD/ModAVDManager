# A structural JSON reader for the daemon's bounded status file. String values
# are never emitted. At the root, retain only the expected bool/enum fields.
function invalid() {
    print "proxy-state-read invalid"
    exit
}
function ws(    c) {
    while (pos <= n) {
        c = substr(src, pos, 1)
        if (c != " " && c != "\r" && c != "\n" && c != "\t") break
        ++pos
    }
}
function jsonstring(    c,e,h,v,i,k,text) {
    if (substr(src, pos++, 1) != "\"") invalid()
    text = ""
    while (pos <= n) {
        c = substr(src, pos++, 1)
        if (c == "\"") return text
        if (c != "\177" && c ~ /[[:cntrl:]]/) invalid()
        if (c == "\\") {
            e = substr(src, pos++, 1)
            if (e == "u") {
                h = tolower(substr(src, pos, 4))
                if (h !~ /^[0-9a-f][0-9a-f][0-9a-f][0-9a-f]$/) invalid()
                pos += 4
                v = 0
                for (i = 1; i <= 4; ++i) {
                    k = index("0123456789abcdef", substr(h, i, 1))-1
                    v = v*16+k
                }
                # Only ASCII names and enum values matter.
                c = (v >= 32 && v <= 126) ? sprintf("%c", v) : "?"
            } else if (e ~ /^["\\\/]$/) c = e
            else if (e ~ /^[bfnrt]$/) c = "?"
            else invalid()
        }
        # Beyond this length the string cannot be an allowlisted key or value.
        if (length(text) < 32) text = text c
    }
    invalid()
}
function value(depth,    c,v) {
    if (depth > 32) invalid()
    ws()
    c = substr(src, pos, 1)
    if (c == "{") object(depth, 0)
    else if (c == "[") {
        ++pos
        ws()
        if (substr(src, pos, 1) == "]") { ++pos; return "" }
        while (1) {
            value(depth + 1)
            ws()
            c = substr(src, pos++, 1)
            if (c == "]") break
            if (c != ",") invalid()
        }
    } else if (c == "\"") return "string:" jsonstring()
    else if (substr(src, pos, 4) == "true") { pos += 4; return "bool:true" }
    else if (substr(src, pos, 5) == "false") { pos += 5; return "bool:false" }
    else if (substr(src, pos, 4) == "null") pos += 4
    else if (match(substr(src, pos), /^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?/)) pos += RLENGTH
    else invalid()
    return ""
}
function object(depth, root,    key,item,c) {
    ++pos
    ws()
    if (substr(src, pos, 1) == "}") { ++pos; return }
    while (1) {
        ws()
        key = jsonstring()
        ws()
        if (substr(src, pos++, 1) != ":") invalid()
        item = value(depth + 1)
        if (root && key == "running") {
            if (++runningKeys > 1) invalid()
            if (item == "bool:true" || item == "bool:false") running = substr(item, 6)
        } else if (root && key == "rules") {
            if (++rulesKeys > 1) invalid()
            if (item ~ /^string:(ok|partial|off|failed)$/) rules = substr(item, 8)
        }
        ws()
        c = substr(src, pos++, 1)
        if (c == "}") return
        if (c != ",") invalid()
    }
}
NR == 1 { src = $0 }
END {
    n = length(src)
    # Control-A cannot occur literally in valid JSON; the shell sets it as
    # the record delimiter. Comparing lengths also detects a final delimiter
    # and refuses truncation, growth, and a different-sized atomic rewrite.
    if (NR != 1 || n != expected || n > 65536) invalid()
    pos = 1
    ws()
    if (substr(src, pos, 1) != "{") invalid()
    object(0, 1)
    ws()
    if (pos <= n) invalid()
    print "proxy-state-read valid"
    if (running != "") print "proxy-state-running " running
    if (rules != "") print "proxy-state-rules " rules
}
