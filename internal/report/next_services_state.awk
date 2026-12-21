# A structural JSON reader for the daemon's bounded status file. String values
# are never emitted. At the root, retain only the expected bool/enum fields.
function invalid() {
    print "proxy-state-read invalid"
    exit
}
function ws(    c) {
    while (pos <= n) {
        c = ch[pos]
        if (c != " " && c != "\r" && c != "\n" && c != "\t") break
        ++pos
    }
}
function jsonstring(    c,e,h,v,i,k,text) {
    if (ch[pos++] != "\"") invalid()
    text = ""
    while (pos <= n) {
        c = ch[pos++]
        if (c == "\"") return text
        if (c != "\177" && c ~ /[[:cntrl:]]/) invalid()
        if (c == "\\") {
            e = ch[pos++]
            if (e == "u") {
                h = tolower(ch[pos] ch[pos+1] ch[pos+2] ch[pos+3])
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
function word(literal,    i,k) {
    k = length(literal)
    for (i = 1; i <= k; ++i) {
        if (ch[pos++] != substr(literal, i, 1)) invalid()
    }
}
function digits() {
    if (ch[pos] !~ /^[0-9]$/) invalid()
    while (ch[pos] ~ /^[0-9]$/) ++pos
}
function number() {
    if (ch[pos] == "-") ++pos
    if (ch[pos] == "0") ++pos
    else digits()
    if (ch[pos] == ".") { ++pos; digits() }
    if (ch[pos] == "e" || ch[pos] == "E") {
        ++pos
        if (ch[pos] == "+" || ch[pos] == "-") ++pos
        digits()
    }
}
function value(depth,    c) {
    if (depth > 32) invalid()
    ws()
    c = ch[pos]
    if (c == "{") object(depth, 0)
    else if (c == "[") {
        ++pos
        ws()
        if (ch[pos] == "]") { ++pos; return "" }
        while (1) {
            value(depth + 1)
            ws()
            c = ch[pos++]
            if (c == "]") break
            if (c != ",") invalid()
        }
    } else if (c == "\"") return "string:" jsonstring()
    else if (c == "t") { word("true"); return "bool:true" }
    else if (c == "f") { word("false"); return "bool:false" }
    else if (c == "n") word("null")
    else if (c ~ /^[-0-9]$/) number()
    else invalid()
    return ""
}
function object(depth, root,    key,item,c) {
    ++pos
    ws()
    if (ch[pos] == "}") { ++pos; return }
    while (1) {
        ws()
        key = jsonstring()
        ws()
        if (ch[pos++] != ":") invalid()
        item = value(depth + 1)
        if (root && key == "running") {
            if (++runningKeys > 1) invalid()
            if (item == "bool:true" || item == "bool:false") running = substr(item, 6)
        } else if (root && key == "rules") {
            if (++rulesKeys > 1) invalid()
            if (item ~ /^string:(ok|partial|off|failed)$/) rules = substr(item, 8)
        }
        ws()
        c = ch[pos++]
        if (c == "}") return
        if (c != ",") invalid()
    }
}
NR == 1 { src = $0 }
NR == 2 { end = $0 }
END {
    # sh bounded and byte-counted the decoded snapshot. The final marker
    # confirms the full stream is here. Never compare awk characters to bytes.
    if (NR != 2 || end != "next-state-end") invalid()
    n = split(src, ch, "")
    pos = 1
    ws()
    if (ch[pos] != "{") invalid()
    object(0, 1)
    ws()
    if (pos <= n) invalid()
    print "proxy-state-read valid"
    if (running != "") print "proxy-state-running " running
    if (rules != "") print "proxy-state-rules " rules
}
