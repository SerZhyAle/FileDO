#Requires -Version 7.0
<#
.SYNOPSIS
  Measures how much agents use FileDO operations against improvised or native tools (FILEDO-0355).

.DESCRIPTION
  Reads the Claude Code transcript store (one .jsonl per session, subagents included) and counts shell calls
  (Bash and PowerShell) per time window, project and work-step family, in two ways: a call that runs a FileDO
  operation (`filedo <verb>`) and a call that does the same kind of step with an improvised or native tool
  (Copy-Item, Get-FileHash, Get-ChildItem, sed -i, Start-Sleep, Get-CimInstance, Remove-Item ..). For each way
  it reports hard failures, median and 90th-percentile time, and the exit-code spread of the FileDO calls. It
  also counts the throwaway scripts agents wrote into scratch or temp paths.

  Calls of the functions of `filedo mcp` (tool names mcp__<server with "filedo">__<function>) count as FileDO
  calls of their family. Calls that only ask what FileDO can do (help, commands, can, version, a bare `filedo`)
  are counted apart; their share and the MCP share are shares of all FileDO calls. Four pieces are told apart
  as well, each FileDO against native: disk sizes, name search, administrator questions, past events (FILEDO-1052).

  Privacy: the command text of a call is read in memory only, to pick the family and way. The two output files
  hold counts, project folder names, dates and exit codes - never a command, a path from a call, or any
  conversation text. -SelfTest proves that on a synthetic store.

  Method (agent-cost skill, step 1): one call is counted once by its tool_use id (forked sessions replay
  records); the store is walked recursively; a hard failure is the result's is_error flag; only records that
  begin {"parentUuid" are read (request-blob records repeat whole conversations); medians and p90, no means.
  The family patterns are patterns on text, not a reading of intent.

.PARAMETER Root
  The transcript store. Default: ~/.claude/projects (each first-level folder is one project).
.PARAMETER Window
  name=start,end (local time, ISO). End empty or `now` = the moment of the scan. Several windows in one
  string are separated by ';'. Default: the four windows of FILEDO-0355 (A, the two placebo halves A1 and A2,
  and B since the installed build). `name=last:N,end` is a window by count: the last N calls of the counted
  kinds (FileDO, MCP, native pattern, piece) before `end`.
.PARAMETER OutDir
  Where adoption.json and adoption.md go. Default: temp/evidence/agent-adoption-<run-id>.
.PARAMETER Baseline
  An earlier adoption.json: its windows are printed beside this run's headline numbers.
.PARAMETER Build
  The FileDO build the newest window starts at (recorded in the output). Default 2612141256.
.PARAMETER SelfTest
  Classification table, synthetic store (de-duplication, privacy marker) and manifest verb coverage.

  Exit codes: 0 done / pass, 1 a defect (self-test failed), 2 could not verify (store missing or empty).
#>
[CmdletBinding()]
param(
    [string]$Root = (Join-Path $HOME '.claude/projects'),
    [string[]]$Window = @(
        'A=2026-11-23T00:00,2026-12-14T00:00',
        'A1=2026-11-23T00:00,2026-12-03T12:00',
        'A2=2026-12-03T12:00,2026-12-14T00:00',
        'B=2026-12-14T12:56,now'
    ),
    [string]$OutDir = '',
    [string]$Baseline = '',
    [string]$Build = '2612141256',
    [switch]$SelfTest
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')

$scannerSource = @'
using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Text;
using System.Text.Json;
using System.Text.RegularExpressions;

public sealed class WindowSpec
{
    public string Name;
    public DateTime StartUtc;
    public DateTime EndUtc;
    public string StartLocal;
    public string EndLocal;
    public int LastN;
    public long Counted;
}

public sealed class Stat
{
    public long N;
    public long Fail;
    public long FailVerdict;
    public List<float> Ms = new List<float>();
}

public sealed class Classification
{
    public List<string> FiledoFams = new List<string>();
    public List<string> NativeFams = new List<string>();
    public bool FiledoOp;
    public bool FiledoOther;
    public bool FiledoUnknown;
    public bool Ask;
    public bool Mcp;
    public List<string> FiledoPieces = new List<string>();
    public List<string> NativePieces = new List<string>();

    public bool FiledoAny { get { return FiledoOp || FiledoOther || FiledoUnknown || Ask || Mcp; } }
    public bool AskOnly { get { return Ask && !FiledoOp && !FiledoOther && !FiledoUnknown; } }
    public bool Counted { get { return FiledoAny || NativeFams.Count > 0 || NativePieces.Count > 0; } }
}

public static class AdoptionScan
{
    public static readonly string[] Families =
        { "copy", "verify", "browse", "text-edit", "text-check", "wait", "system-query", "delete-move", "archive-backup" };

    static readonly Dictionary<string, string> Verbs = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase)
    {
        { "copy", "copy" }, { "cp", "copy" }, { "fastcopy", "copy" }, { "synccopy", "copy" }, { "balanced", "copy" },
        { "maxcopy", "copy" }, { "smartcopy", "copy" }, { "safecopy", "copy" }, { "offload", "copy" }, { "mirror", "copy" },
        { "compare", "verify" }, { "hash", "verify" },
        { "list", "browse" }, { "sizes", "browse" }, { "info", "browse" },
        { "replace-text", "text-edit" },
        { "text-info", "text-check" },
        { "wait", "wait" },
        { "query", "system-query" }, { "holders", "system-query" },
        { "delete", "delete-move" }, { "move", "delete-move" }, { "undo", "delete-move" },
        { "archive", "archive-backup" }, { "backup", "archive-backup" }, { "restore", "archive-backup" }
    };

    static readonly HashSet<string> OtherVerbs = new HashSet<string>(StringComparer.OrdinalIgnoreCase)
    {
        "apply", "assistant", "attrib", "can", "chain", "find-text", "mkdir", "read-text", "touch", "vm", "power", "write-text", "check", "check-duplicates", "clean", "commands", "disk-manager", "dm", "fdsec", "fill", "from",
        "gui", "help", "help-pages", "hist", "job", "menu-icons", "open", "probe", "quit", "receipt", "recover", "rehash",
        "reveal", "screens", "secure", "select", "selftest", "settings", "setup", "show", "speed", "status", "test", "tray", "ui",
        "ui-drive", "ui-showcase", "unsecure", "vd", "version", "wipe"
    };

    static Regex Rx(string p)
    {
        return new Regex(p, RegexOptions.IgnoreCase | RegexOptions.CultureInvariant | RegexOptions.Multiline | RegexOptions.Compiled,
            TimeSpan.FromSeconds(2));
    }

    const string Pos = @"(?:^|[;&|(])\s*";

    static readonly Regex FiledoCall = Rx(
        @"(?:^|[;&|(]|\$\()\s*(?:&\s*)?[""']?(?:[^\s""';&|()]*[\\/])?filedo(?:\.exe)?[""']?(?=\s|$|[;&|)])(?<rest>[^\r\n;&|)]*)");

    static readonly Dictionary<string, Regex> Native = new Dictionary<string, Regex>
    {
        { "copy", Rx(@"\b(?:Copy-Item|robocopy|xcopy)\b|" + Pos + @"(?:cp|copy)(?=\s)") },
        { "verify", Rx(@"\bGet-FileHash\b|\b(?:sha1sum|sha256sum|md5sum)\b|\bcertutil(?:\.exe)?\b[^\r\n]*-hashfile") },
        { "browse", Rx(@"\b(?:Get-ChildItem|gci|Get-Item)\b|" + Pos + @"(?:ls|dir|find|du|tree)(?=\s|$)|\bIO\.(?:Directory|DirectoryInfo)\]?::?(?:GetFiles|EnumerateFiles|GetDirectories)|\bMeasure-Object\b[^\r\n]*\bLength\b") },
        { "text-check", Rx(@"\b(?:CRLF|BOM)\b|ReadAllBytes|0x0D\b|\[byte\]\s*13\b|\[char\]\s*13\b|" + Pos + @"file(?=\s+\S)|-Encoding\s+Byte|\bFormat-Hex\b|\bxxd\b|\bod\s+-[a-z]*c") },
        { "wait", Rx(@"\bStart-Sleep\b|" + Pos + @"sleep\s+\d|\btimeout(?:\.exe)?\s+/t\b|\bWait-(?:Process|Job)\b|\bping\s+-n\s+\d+\s+127\.0\.0\.1") },
        { "system-query", Rx(@"\b(?:Get-CimInstance|Get-WmiObject|Get-Process|Get-PSDrive|Get-Disk|Get-Volume|Get-Partition|Get-PnpDevice|Get-ComputerInfo|Get-Counter|Get-NetAdapter)\b|" + Pos + @"(?:tasklist|wmic|systeminfo)(?:\.exe)?(?=\s|$)") },
        { "delete-move", Rx(@"\b(?:Remove-Item|Move-Item|Rename-Item)\b|" + Pos + @"(?:rm|del|erase|rd|rmdir|mv|move|ren|rename)(?=\s)|\bIO\.(?:File|Directory)\]?::(?:Delete|Move)\(") },
        { "archive-backup", Rx(@"\b(?:Compress-Archive|Expand-Archive)\b|" + Pos + @"(?:7z|7za|tar|zip|unzip)(?:\.exe)?(?=\s)") }
    };

    static readonly Regex SedInPlace = Rx(@"\bsed\s+(?:-[a-z]*i|--in-place)|\bperl\s+-[a-z]*(?:pi|ip)\b");
    static readonly Regex ReplaceTok = Rx(@"-replace\b|\.Replace\(|\bre\.sub\(|\.replace\(");
    static readonly Regex WriteTok = Rx(@"\b(?:Set-Content|WriteAllText|WriteAllLines|Out-File|Add-Content)\b|\.write\(|\bwrite_text\b");
    static readonly Regex ScriptReads = Rx(@"ReadAllText|Get-Content|\bopen\(|read_text|Set-Content|WriteAllText|\.write\(");

    public static bool IsKnownVerb(string w)
    {
        return w != null && (Verbs.ContainsKey(w) || OtherVerbs.Contains(w));
    }

    public static readonly string[] Pieces = { "disk-size", "name-search", "admin-question", "past-events" };

    static readonly Dictionary<string, Regex> NativePiece = new Dictionary<string, Regex>
    {
        { "disk-size", Rx(@"\bMeasure-Object\b[^\r\n]*\bLength\b|" + Pos + @"du(?=\s|$)") },
        { "name-search", Rx(@"\b(?:Get-ChildItem|gci|ls|dir)\b[^\r\n|;]*\s-(?:Filter|Include)\b|" + Pos + @"find\s[^\r\n|;]*-i?name\b|\bdir\b[^\r\n|;&]*\s/s\b") },
        { "admin-question", Rx(@"-Verb\s+RunAs\b|\bGet-StorageReliabilityCounter\b|" + Pos + @"(?:handle(?:64)?|openfiles)(?:\.exe)?(?=\s|$)") },
        { "past-events", Rx(@"\b(?:Get-WinEvent|Get-EventLog)\b|" + Pos + @"wevtutil(?:\.exe)?(?=\s|$)") }
    };

    static readonly Dictionary<string, string> McpFuncs = new Dictionary<string, string>(StringComparer.Ordinal)
    {
        { "sizes", "browse" }, { "list", "browse" }, { "file_info", "browse" },
        { "checksum", "verify" }, { "compare", "verify" }, { "replace_text", "text-edit" }, { "copy", "copy" },
        { "move", "delete-move" }, { "delete", "delete-move" }, { "undo", "delete-move" }, { "wait", "wait" },
        { "processes", "system-query" }, { "past", "system-query" }
    };

    static readonly Regex AskTok = Rx(@"(?:^|\s)(?:\?|/\?|-\?|--help|/help)(?=\s|$)|^\s*(?:-\S+\s+)*(?:\S+\s+)?help(?=\s|$)");

    // The function name of a call of `filedo mcp`, or null for any other tool.
    public static string McpFunction(string tool)
    {
        if (tool == null || !tool.StartsWith("mcp__", StringComparison.Ordinal)) return null;
        int at = tool.IndexOf("__", 5, StringComparison.Ordinal);
        if (at < 0) return null;
        return tool.Substring(5, at - 5).IndexOf("filedo", StringComparison.OrdinalIgnoreCase) >= 0 ? tool.Substring(at + 2) : null;
    }

    public static Classification ClassifyMcp(string func, bool hasName, bool hasDetails)
    {
        var c = new Classification();
        c.Mcp = true;
        string fam;
        if (McpFuncs.TryGetValue(func, out fam)) { c.FiledoOp = true; c.FiledoFams.Add(fam); }
        else if (func == "find_text" || func == "read_text") c.FiledoOther = true; // as their verbs in OtherVerbs
        else c.FiledoUnknown = true;
        if (func == "sizes") c.FiledoPieces.Add("disk-size");
        if (func == "list" && hasName) c.FiledoPieces.Add("name-search");
        if (func == "processes" && hasDetails) c.FiledoPieces.Add("admin-question");
        if (func == "past") c.FiledoPieces.Add("past-events");
        return c;
    }

    static void AddFiledoPiece(Classification c, string verb, string rest)
    {
        string piece = null;
        var toks = rest.Split(new[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
        Func<string, bool> has = w => toks.Any(t => t.Equals(w, StringComparison.OrdinalIgnoreCase)
            || t.StartsWith(w + "=", StringComparison.OrdinalIgnoreCase));
        if (verb == "sizes") piece = "disk-size";
        else if (verb == "list" && has("--name")) piece = "name-search";
        else if (verb == "holders") piece = "admin-question";
        else if (verb == "query" && (has("past") || has("events"))) piece = "past-events";
        else if (verb == "query" && has("processes") && has("--details")) piece = "admin-question";
        if (piece != null && !c.FiledoPieces.Contains(piece)) c.FiledoPieces.Add(piece);
    }

    static bool LooksLikeTarget(string t)
    {
        if (t.Length == 1) return true;
        return t.IndexOfAny(new[] { ':', '\\', '/', '.', '*', '$', '%', '"', '\'' }) >= 0;
    }

    static string VerbFrom(string rest)
    {
        var toks = rest.Split(new[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
        int i = 0;
        while (i < toks.Length && toks[i].StartsWith("-", StringComparison.Ordinal)) i++;
        if (i >= toks.Length) return null;
        string t = toks[i].Trim('"', '\'');
        if (t.Length == 0) return null;
        if (IsKnownVerb(t)) return t.ToLowerInvariant();
        if (LooksLikeTarget(t))
        {
            for (int j = i + 1; j < toks.Length; j++)
            {
                if (toks[j].StartsWith("-", StringComparison.Ordinal)) continue;
                string u = toks[j].Trim('"', '\'');
                if (IsKnownVerb(u)) return u.ToLowerInvariant();
                break;
            }
            return null;
        }
        return t.ToLowerInvariant();
    }

    static bool SafeMatch(Regex r, string s)
    {
        try { return r.IsMatch(s); }
        catch (RegexMatchTimeoutException) { return false; }
    }

    public static Classification Classify(string cmd)
    {
        var c = new Classification();
        if (string.IsNullOrEmpty(cmd)) return c;
        try
        {
            foreach (Match m in FiledoCall.Matches(cmd))
            {
                string rest = m.Groups["rest"].Value;
                string verb = VerbFrom(rest);
                if (verb == "help" || verb == "commands" || verb == "can" || verb == "version"
                    || rest.Trim().Trim('"', '\'').Length == 0 || SafeMatch(AskTok, rest)) { c.Ask = true; continue; }
                if (verb == null) { c.FiledoOther = true; continue; }
                AddFiledoPiece(c, verb, rest);
                string fam;
                if (Verbs.TryGetValue(verb, out fam))
                {
                    c.FiledoOp = true;
                    if (!c.FiledoFams.Contains(fam)) c.FiledoFams.Add(fam);
                }
                else if (OtherVerbs.Contains(verb)) c.FiledoOther = true;
                else c.FiledoUnknown = true;
            }
        }
        catch (RegexMatchTimeoutException) { }
        foreach (var kv in Native)
        {
            if (c.FiledoFams.Contains(kv.Key)) continue;
            if (SafeMatch(kv.Value, cmd)) c.NativeFams.Add(kv.Key);
        }
        if (!c.FiledoFams.Contains("text-edit") &&
            (SafeMatch(SedInPlace, cmd) || (SafeMatch(ReplaceTok, cmd) && SafeMatch(WriteTok, cmd))))
            c.NativeFams.Add("text-edit");
        foreach (var kv in NativePiece)
        {
            if (c.FiledoPieces.Contains(kv.Key)) continue;
            if (SafeMatch(kv.Value, cmd)) c.NativePieces.Add(kv.Key);
        }
        return c;
    }

    // "f:copy,n:browse,other,unknown" - a stable signature of a classification, for the self-test.
    public static string Signature(string cmd)
    {
        var c = Classify(cmd);
        var parts = new List<string>();
        foreach (var f in c.FiledoFams) parts.Add("f:" + f);
        foreach (var f in c.NativeFams) parts.Add("n:" + f);
        if (c.FiledoOther) parts.Add("other");
        if (c.FiledoUnknown) parts.Add("unknown");
        if (c.Ask) parts.Add("ask");
        foreach (var x in c.FiledoPieces) parts.Add("pf:" + x);
        foreach (var x in c.NativePieces) parts.Add("pn:" + x);
        parts.Sort(StringComparer.Ordinal);
        return string.Join(",", parts);
    }

    public static string Label(string folder)
    {
        if (folder.StartsWith("C--Users-", StringComparison.OrdinalIgnoreCase)) return "(scratch)";
        var m = Regex.Match(folder, @"^[A-Za-z]--(?:(?:WINDOWS|WEB|ANDROID|MIX)-)?(.+)$", RegexOptions.IgnoreCase);
        return m.Success ? m.Groups[1].Value : folder;
    }

    static readonly HashSet<string> ScriptExt = new HashSet<string>(StringComparer.OrdinalIgnoreCase)
        { ".ps1", ".py", ".js", ".mjs", ".sh", ".cmd", ".bat" };

    static bool IsScratchScript(string path)
    {
        string ext = Path.GetExtension(path);
        if (!ScriptExt.Contains(ext)) return false;
        string p = path.Replace('\\', '/').ToLowerInvariant();
        return p.Contains("/scratchpad/") || p.Contains("/temp/") || p.Contains("/tmp/") || p.Contains("/scratch");
    }

    sealed class Pending
    {
        public List<Stat> Stats = new List<Stat>();
        public List<string> Windows = new List<string>();
        public bool FiledoOp;
        public DateTime Ts;
    }

    static string Str(JsonElement e, string name)
    {
        JsonElement v;
        if (e.ValueKind == JsonValueKind.Object && e.TryGetProperty(name, out v) && v.ValueKind == JsonValueKind.String)
            return v.GetString();
        return null;
    }

    static string ContentHead(JsonElement block)
    {
        JsonElement c;
        if (!block.TryGetProperty("content", out c)) return null;
        if (c.ValueKind == JsonValueKind.String) return c.GetString();
        if (c.ValueKind == JsonValueKind.Array)
        {
            foreach (var x in c.EnumerateArray())
            {
                string t = Str(x, "text");
                if (t != null) return t;
            }
        }
        return null;
    }

    // null for a tool that is not counted
    static Classification ClassifyUse(string name, JsonElement inp)
    {
        if (name == "Bash" || name == "PowerShell")
        {
            string cmd = Str(inp, "command");
            return cmd == null ? null : Classify(cmd);
        }
        string func = McpFunction(name);
        if (func == null) return null;
        JsonElement v;
        bool details = inp.TryGetProperty("details", out v) && v.ValueKind == JsonValueKind.True;
        return ClassifyMcp(func, !string.IsNullOrEmpty(Str(inp, "name")), details);
    }

    // A window by count starts at the N-th newest counted call before its end.
    static void SetStartsByCount(string root, WindowSpec[] windows)
    {
        var byCount = windows.Where(w => w.LastN > 0).ToArray();
        if (byCount.Length == 0) return;
        var seen = new HashSet<string>(StringComparer.Ordinal);
        var times = new List<DateTime>();
        foreach (var path in Directory.EnumerateFiles(root, "*.jsonl", SearchOption.AllDirectories))
        {
            try
            {
                using (var fs = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite, 1 << 20))
                using (var sr = new StreamReader(fs, new UTF8Encoding(false), true, 1 << 20))
                {
                    string line;
                    while ((line = sr.ReadLine()) != null)
                    {
                        if (!line.StartsWith("{\"parentUuid\":", StringComparison.Ordinal)) continue;
                        if (line.IndexOf("\"tool_use\"", StringComparison.Ordinal) < 0) continue;
                        try
                        {
                            using (var doc = JsonDocument.Parse(line))
                            {
                                var re = doc.RootElement;
                                JsonElement msg, content, inp;
                                if (Str(re, "type") != "assistant") continue;
                                if (!re.TryGetProperty("message", out msg) || msg.ValueKind != JsonValueKind.Object) continue;
                                if (!msg.TryGetProperty("content", out content) || content.ValueKind != JsonValueKind.Array) continue;
                                DateTimeOffset dto;
                                string tss = Str(re, "timestamp");
                                if (tss == null || !DateTimeOffset.TryParse(tss, CultureInfo.InvariantCulture,
                                        DateTimeStyles.AssumeUniversal | DateTimeStyles.AdjustToUniversal, out dto)) continue;
                                foreach (var b in content.EnumerateArray())
                                {
                                    if (Str(b, "type") != "tool_use") continue;
                                    string id = Str(b, "id");
                                    if (id == null || !b.TryGetProperty("input", out inp) || inp.ValueKind != JsonValueKind.Object) continue;
                                    var c = ClassifyUse(Str(b, "name"), inp);
                                    if (c != null && c.Counted && seen.Add(id)) times.Add(dto.UtcDateTime);
                                }
                            }
                        }
                        catch (JsonException) { }
                    }
                }
            }
            catch (IOException) { }
        }
        times.Sort();
        foreach (var w in byCount)
        {
            var before = times.Where(t => t < w.EndUtc).ToList();
            w.StartUtc = before.Count == 0 ? w.EndUtc : before[Math.Max(0, before.Count - w.LastN)];
            w.Counted = before.Count(t => t >= w.StartUtc);
            w.StartLocal = TimeZoneInfo.ConvertTimeFromUtc(w.StartUtc, TimeZoneInfo.Local).ToString("yyyy-MM-dd HH:mm", CultureInfo.InvariantCulture);
        }
    }

    static double Pct(List<float> sorted, double q)
    {
        if (sorted.Count == 0) return -1;
        int i = (int)Math.Round(q * (sorted.Count - 1));
        return sorted[i];
    }

    public static string Scan(string root, WindowSpec[] windows, bool byProject, string buildNote)
    {
        var stats = new Dictionary<string, Stat>(StringComparer.Ordinal);
        var days = new Dictionary<string, long[]>(StringComparer.Ordinal);
        var exits = new Dictionary<string, long>(StringComparer.Ordinal);
        var sessions = new Dictionary<string, HashSet<string>>(StringComparer.Ordinal);
        var seen = new HashSet<string>(StringComparer.Ordinal);
        SetStartsByCount(root.TrimEnd('\\', '/'), windows);
        DateTime earliest = windows.Min(w => w.StartUtc);
        long filesScanned = 0, filesSkipped = 0, shellCalls = 0, duplicateCalls = 0;
        var tz = TimeZoneInfo.Local;
        string rootTrim = root.TrimEnd('\\', '/');

        Func<WindowSpec, string, string, string, Stat> get = (w, proj, fam, way) =>
        {
            string k = w.Name + "\t" + proj + "\t" + fam + "\t" + way;
            Stat s;
            if (!stats.TryGetValue(k, out s)) { s = new Stat(); stats[k] = s; }
            return s;
        };

        foreach (var path in Directory.EnumerateFiles(rootTrim, "*.jsonl", SearchOption.AllDirectories))
        {
            DateTime mt;
            try { mt = File.GetLastWriteTimeUtc(path); } catch (IOException) { continue; }
            if (mt < earliest) { filesSkipped++; continue; }
            filesScanned++;
            string rel = path.Substring(rootTrim.Length).TrimStart('\\', '/').Replace('\\', '/');
            string folder = (byProject && rel.Contains("/")) ? rel.Substring(0, rel.IndexOf('/')) : Path.GetFileName(rootTrim);
            string project = Label(folder);
            bool sub = rel.Contains("/subagents/");
            var pending = new Dictionary<string, Pending>(StringComparer.Ordinal);

            FileStream fs;
            try { fs = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite, 1 << 20); }
            catch (IOException) { continue; }
            using (fs)
            using (var sr = new StreamReader(fs, new UTF8Encoding(false), true, 1 << 20))
            {
                string line;
                while ((line = sr.ReadLine()) != null)
                {
                    if (!line.StartsWith("{\"parentUuid\":", StringComparison.Ordinal)) continue;
                    bool hasUse = line.IndexOf("\"tool_use\"", StringComparison.Ordinal) >= 0;
                    bool hasRes = line.IndexOf("\"tool_result\"", StringComparison.Ordinal) >= 0;
                    if (!hasUse && !hasRes) continue;
                    JsonDocument doc;
                    try { doc = JsonDocument.Parse(line); }
                    catch (JsonException) { continue; }
                    using (doc)
                    {
                        var re = doc.RootElement;
                        string rtype = Str(re, "type");
                        JsonElement msg, content;
                        if (!re.TryGetProperty("message", out msg) || msg.ValueKind != JsonValueKind.Object) continue;
                        if (!msg.TryGetProperty("content", out content) || content.ValueKind != JsonValueKind.Array) continue;
                        string tss = Str(re, "timestamp");
                        DateTimeOffset dto;
                        if (tss == null || !DateTimeOffset.TryParse(tss, CultureInfo.InvariantCulture,
                                DateTimeStyles.AssumeUniversal | DateTimeStyles.AdjustToUniversal, out dto)) continue;
                        DateTime ts = dto.UtcDateTime;

                        if (rtype == "assistant" && hasUse)
                        {
                            foreach (var b in content.EnumerateArray())
                            {
                                if (Str(b, "type") != "tool_use") continue;
                                string name = Str(b, "name");
                                if (name != "Bash" && name != "PowerShell" && name != "Write" && McpFunction(name) == null) continue;
                                string id = Str(b, "id");
                                if (id == null) continue;
                                if (!seen.Add(id)) { duplicateCalls++; continue; }
                                var wins = new List<WindowSpec>();
                                foreach (var w in windows) if (ts >= w.StartUtc && ts < w.EndUtc) wins.Add(w);
                                if (wins.Count == 0) continue;
                                JsonElement inp;
                                if (!b.TryGetProperty("input", out inp) || inp.ValueKind != JsonValueKind.Object) continue;

                                if (name == "Write")
                                {
                                    string fp = Str(inp, "file_path");
                                    if (fp == null || !IsScratchScript(fp)) continue;
                                    string body = Str(inp, "content");
                                    bool textEdit = body != null && SafeMatch(ReplaceTok, body) && SafeMatch(ScriptReads, body);
                                    foreach (var w in wins)
                                    {
                                        get(w, project, "script", "write").N++;
                                        get(w, "*", "script", "write").N++;
                                        if (textEdit)
                                        {
                                            get(w, project, "script-text-edit", "write").N++;
                                            get(w, "*", "script-text-edit", "write").N++;
                                        }
                                    }
                                    continue;
                                }

                                var cls = ClassifyUse(name, inp);
                                if (cls == null) continue;
                                shellCalls++;
                                var p = new Pending { Ts = ts, FiledoOp = cls.FiledoOp };
                                foreach (var w in wins)
                                {
                                    p.Windows.Add(w.Name);
                                    foreach (string pr in new[] { project, "*" })
                                    {
                                        var all = new List<Stat>();
                                        all.Add(get(w, pr, "*", "all"));
                                        all.Add(get(w, pr, "*", sub ? "all-sub" : "all-main"));
                                        if (cls.FiledoOp) all.Add(get(w, pr, "*", "filedo-op"));
                                        if (cls.FiledoOther) all.Add(get(w, pr, "filedo-other", "filedo"));
                                        if (cls.FiledoUnknown) all.Add(get(w, pr, "filedo-unknown", "filedo"));
                                        if (cls.NativeFams.Count > 0) all.Add(get(w, pr, "*", "native-any"));
                                        foreach (var f in cls.FiledoFams) all.Add(get(w, pr, f, "filedo"));
                                        foreach (var f in cls.NativeFams) all.Add(get(w, pr, f, "native"));
                                        if (cls.FiledoAny) all.Add(get(w, pr, "*", "filedo-any"));
                                        if (cls.AskOnly) all.Add(get(w, pr, "*", "ask"));
                                        if (cls.Mcp) all.Add(get(w, pr, "*", "mcp"));
                                        foreach (var x in cls.FiledoPieces)
                                        {
                                            all.Add(get(w, pr, "piece:" + x, "filedo"));
                                            if (cls.Mcp) all.Add(get(w, pr, "piece:" + x, "mcp"));
                                        }
                                        foreach (var x in cls.NativePieces) all.Add(get(w, pr, "piece:" + x, "native"));
                                        foreach (var s in all) { s.N++; p.Stats.Add(s); }
                                    }
                                    string dk = w.Name + "\t" + TimeZoneInfo.ConvertTimeFromUtc(ts, tz).ToString("yyyy-MM-dd", CultureInfo.InvariantCulture);
                                    long[] d;
                                    if (!days.TryGetValue(dk, out d)) { d = new long[3]; days[dk] = d; }
                                    d[0]++;
                                    if (cls.FiledoOp) d[1]++;
                                    if (cls.NativeFams.Count > 0) d[2]++;
                                    string sk = w.Name + "\t" + (sub ? "sub" : "main");
                                    HashSet<string> hs;
                                    if (!sessions.TryGetValue(sk, out hs)) { hs = new HashSet<string>(StringComparer.Ordinal); sessions[sk] = hs; }
                                    hs.Add(path);
                                    if (cls.FiledoOp)
                                    {
                                        string fk = w.Name + "\tfiledo";
                                        HashSet<string> hf;
                                        if (!sessions.TryGetValue(fk, out hf)) { hf = new HashSet<string>(StringComparer.Ordinal); sessions[fk] = hf; }
                                        hf.Add(path);
                                    }
                                }
                                pending[id] = p;
                            }
                        }
                        else if (rtype == "user" && hasRes)
                        {
                            foreach (var b in content.EnumerateArray())
                            {
                                if (Str(b, "type") != "tool_result") continue;
                                string tid = Str(b, "tool_use_id");
                                Pending p;
                                if (tid == null || !pending.TryGetValue(tid, out p)) continue;
                                pending.Remove(tid);
                                JsonElement ie;
                                bool isErr = b.TryGetProperty("is_error", out ie) && ie.ValueKind == JsonValueKind.True;
                                int code = isErr ? -1 : 0;
                                if (isErr)
                                {
                                    string head = ContentHead(b);
                                    if (head != null && head.StartsWith("Exit code ", StringComparison.Ordinal))
                                    {
                                        int e = 10;
                                        int v = 0;
                                        while (e < head.Length && head[e] >= '0' && head[e] <= '9' && e < 16) { v = v * 10 + (head[e] - '0'); e++; }
                                        if (e > 10) code = v;
                                    }
                                }
                                double ms = (ts - p.Ts).TotalMilliseconds;
                                foreach (var s in p.Stats)
                                {
                                    if (isErr) s.Fail++;
                                    if (isErr && (code == 1 || code == 2)) s.FailVerdict++;
                                    if (ms >= 0) s.Ms.Add((float)ms);
                                }
                                if (p.FiledoOp)
                                    foreach (var wn in p.Windows)
                                    {
                                        string ek = wn + "\t" + code.ToString(CultureInfo.InvariantCulture);
                                        long cur;
                                        exits.TryGetValue(ek, out cur);
                                        exits[ek] = cur + 1;
                                    }
                            }
                        }
                    }
                }
            }
        }

        using (var ms2 = new MemoryStream())
        {
            using (var w = new Utf8JsonWriter(ms2))
            {
                w.WriteStartObject();
                w.WriteString("tool", "measure-agent-adoption");
                w.WriteNumber("schema", 1);
                w.WriteString("generatedAt", DateTime.Now.ToString("yyyy-MM-dd HH:mm", CultureInfo.InvariantCulture));
                w.WriteString("build", buildNote);
                w.WriteString("timeZone", tz.Id);
                w.WriteNumber("filesScanned", filesScanned);
                w.WriteNumber("filesSkippedByDate", filesSkipped);
                w.WriteNumber("duplicateCallsDropped", duplicateCalls);
                w.WriteStartArray("windows");
                foreach (var win in windows)
                {
                    w.WriteStartObject();
                    w.WriteString("name", win.Name);
                    w.WriteString("start", win.StartLocal);
                    w.WriteString("end", win.EndLocal);
                    w.WriteNumber("lastN", win.LastN);
                    w.WriteNumber("counted", win.Counted);
                    w.WriteNumber("hours", Math.Round((win.EndUtc - win.StartUtc).TotalHours, 1));
                    HashSet<string> hm, hsub;
                    sessions.TryGetValue(win.Name + "\tmain", out hm);
                    sessions.TryGetValue(win.Name + "\tsub", out hsub);
                    w.WriteNumber("sessionsMain", hm == null ? 0 : hm.Count);
                    w.WriteNumber("sessionsSub", hsub == null ? 0 : hsub.Count);
                    HashSet<string> hfd;
                    sessions.TryGetValue(win.Name + "\tfiledo", out hfd);
                    w.WriteNumber("sessionsFiledo", hfd == null ? 0 : hfd.Count);
                    w.WriteEndObject();
                }
                w.WriteEndArray();
                w.WriteStartArray("stats");
                foreach (var kv in stats.OrderBy(k => k.Key, StringComparer.Ordinal))
                {
                    var p = kv.Key.Split('\t');
                    var sorted = new List<float>(kv.Value.Ms);
                    sorted.Sort();
                    w.WriteStartObject();
                    w.WriteString("window", p[0]);
                    w.WriteString("project", p[1]);
                    w.WriteString("family", p[2]);
                    w.WriteString("way", p[3]);
                    w.WriteNumber("n", kv.Value.N);
                    w.WriteNumber("fail", kv.Value.Fail);
                    w.WriteNumber("failVerdict", kv.Value.FailVerdict);
                    w.WriteNumber("timed", sorted.Count);
                    w.WriteNumber("medianMs", Math.Round(Pct(sorted, 0.5), 0));
                    w.WriteNumber("p90Ms", Math.Round(Pct(sorted, 0.9), 0));
                    w.WriteEndObject();
                }
                w.WriteEndArray();
                w.WriteStartArray("days");
                foreach (var kv in days.OrderBy(k => k.Key, StringComparer.Ordinal))
                {
                    var p = kv.Key.Split('\t');
                    w.WriteStartObject();
                    w.WriteString("window", p[0]);
                    w.WriteString("date", p[1]);
                    w.WriteNumber("calls", kv.Value[0]);
                    w.WriteNumber("filedoOp", kv.Value[1]);
                    w.WriteNumber("nativeAny", kv.Value[2]);
                    w.WriteEndObject();
                }
                w.WriteEndArray();
                w.WriteStartArray("exitCodes");
                foreach (var kv in exits.OrderBy(k => k.Key, StringComparer.Ordinal))
                {
                    var p = kv.Key.Split('\t');
                    w.WriteStartObject();
                    w.WriteString("window", p[0]);
                    w.WriteNumber("code", int.Parse(p[1], CultureInfo.InvariantCulture));
                    w.WriteNumber("n", kv.Value);
                    w.WriteEndObject();
                }
                w.WriteEndArray();
                w.WriteEndObject();
            }
            return Encoding.UTF8.GetString(ms2.ToArray());
        }
    }
}
'@

if (-not ('AdoptionScan' -as [type])) {
    Add-Type -TypeDefinition $scannerSource -Language CSharp
}

function ConvertTo-WindowSpec {
    param([string[]]$Spec)
    $list = New-Object System.Collections.Generic.List[WindowSpec]
    $now = Get-Date
    # several windows may be given as one string, separated by ';' (a command line cannot carry an array of strings with commas)
    $Spec = @($Spec | ForEach-Object { $_ -split ';' } | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    foreach ($s in $Spec) {
        if ($s -notmatch '^\s*([^=,\s]+)\s*=\s*([^,]+?)\s*,\s*(.*?)\s*$') { throw "bad -Window '$s' (expected name=start,end)" }
        $name = $Matches[1]; $a = $Matches[2]; $b = $Matches[3]
        $lastN = 0
        if ($a -match '^last:(\d+)$') { $lastN = [int]$Matches[1]; if ($lastN -lt 1) { throw "window $name needs a count above 0" } }
        $start = if ($lastN) { [datetime]::MinValue } else { [datetime]::Parse($a, [Globalization.CultureInfo]::InvariantCulture) }
        $end = if ([string]::IsNullOrWhiteSpace($b) -or $b -eq 'now') { $now } else { [datetime]::Parse($b, [Globalization.CultureInfo]::InvariantCulture) }
        if ($end -le $start) { throw "window $name ends before it starts" }
        $w = New-Object WindowSpec
        $w.Name = $name
        $w.LastN = $lastN
        $w.StartUtc = if ($lastN) { [datetime]::MinValue } else { $start.ToUniversalTime() }
        $w.EndUtc = $end.ToUniversalTime()
        $w.StartLocal = $start.ToString('yyyy-MM-dd HH:mm', [Globalization.CultureInfo]::InvariantCulture)
        $w.EndLocal = $end.ToString('yyyy-MM-dd HH:mm', [Globalization.CultureInfo]::InvariantCulture)
        $list.Add($w)
    }
    , $list.ToArray()
}

function Format-Pct {
    param($Part, $Whole)
    if (-not $Whole) { return '-' }
    '{0:N1}%' -f (100.0 * $Part / $Whole)
}

function Format-Ms {
    param($Row)
    if ($null -eq $Row -or $Row.timed -le 0) { return '-' }
    '{0:N0}' -f $Row.medianMs
}

function Format-P90 {
    param($Row)
    if ($null -eq $Row -or $Row.timed -le 0) { return '-' }
    '{0:N0}' -f $Row.p90Ms
}

function New-StatIndex {
    param($Data)
    $idx = @{}
    foreach ($r in $Data.stats) { $idx["$($r.window)|$($r.project)|$($r.family)|$($r.way)"] = $r }
    $idx
}

function Get-StatN {
    param($Index, $Win, $Proj, $Fam, $Way)
    $r = $Index["$Win|$Proj|$Fam|$Way"]
    if ($null -eq $r) { 0 } else { [int64]$r.n }
}

function Get-Headline {
    param($Index, $Win)
    $all = Get-StatN $Index $Win '*' '*' 'all'
    $fo = Get-StatN $Index $Win '*' '*' 'filedo-op'
    $nat = Get-StatN $Index $Win '*' '*' 'native-any'
    $ra = $Index["$Win|*|*|all"]; $rf = $Index["$Win|*|*|filedo-op"]; $rn = $Index["$Win|*|*|native-any"]
    [pscustomobject]@{
        Window = $Win; Calls = $all; FiledoOp = $fo; NativeAny = $nat
        Share = if (($fo + $nat) -gt 0) { 100.0 * $fo / ($fo + $nat) } else { [double]::NaN }
        FailAll = if ($ra -and $ra.n) { 100.0 * $ra.fail / $ra.n } else { [double]::NaN }
        FailFiledo = if ($rf -and $rf.n) { 100.0 * $rf.fail / $rf.n } else { [double]::NaN }
        FailNative = if ($rn -and $rn.n) { 100.0 * $rn.fail / $rn.n } else { [double]::NaN }
    }
}

function Format-Num {
    param([double]$V)
    if ([double]::IsNaN($V)) { '-' } else { '{0:N1}' -f $V }
}

function Format-NumPct {
    param([double]$V)
    if ([double]::IsNaN($V)) { '-' } else { '{0:N1}%' -f $V }
}

function Write-AdoptionReport {
    param([string]$Json, [string]$Dir, [string]$BaselinePath)
    New-FileDoDirectory -Path $Dir
    $jsonPath = Join-Path $Dir 'adoption.json'
    $mdPath = Join-Path $Dir 'adoption.md'
    $enc = New-Object System.Text.UTF8Encoding($false)
    [IO.File]::WriteAllText($jsonPath, $Json, $enc)
    $data = $Json | ConvertFrom-Json
    $idx = New-StatIndex $data
    $o = New-Object System.Collections.Generic.List[string]
    $o.Add('# Agent adoption of FileDO operations')
    $o.Add('')
    $o.Add("Generated $($data.generatedAt) ($($data.timeZone)). FileDO build: $($data.build). Transcript files read: $($data.filesScanned), skipped by date: $($data.filesSkippedByDate), repeated tool calls dropped: $($data.duplicateCallsDropped).")
    $o.Add('')
    $o.Add('How to read it: a call is a Bash or PowerShell call, or a call of a function of `filedo mcp`. A FileDO call runs `filedo <operation>`; a native call does the same kind of step with an improvised or native tool, found by a fixed pattern on the command text (patterns on text, not a reading of intent). A call that holds a FileDO operation of a family counts only as FileDO for that family. Time is the result timestamp minus the call timestamp, so it includes any wait for an approval; compare ways, not commands. A failure is the result flag is_error; for FileDO an exit code 1 or 2 is often a verdict (differs, kept, timed out), so the rate is also given without those. The output holds counts only.')
    $o.Add('')
    $o.Add('## Headline')
    $o.Add('')
    $o.Add('| Window | From | To | Hours | Sessions main/sub | Sessions with a FileDO op | Calls (shell + MCP) | FileDO op calls | Native-pattern calls | FileDO share | Fail all | Fail FileDO | Fail native |')
    $o.Add('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
    $heads = @{}
    foreach ($w in $data.windows) {
        $h = Get-Headline $idx $w.name
        $heads[$w.name] = $h
        $o.Add("| $($w.name) | $($w.start) | $($w.end) | $($w.hours) | $($w.sessionsMain)/$($w.sessionsSub) | $($w.sessionsFiledo) | $($h.Calls) | $($h.FiledoOp) | $($h.NativeAny) | $(Format-NumPct $h.Share) | $(Format-NumPct $h.FailAll) | $(Format-NumPct $h.FailFiledo) | $(Format-NumPct $h.FailNative) |")
    }
    $o.Add('')
    $o.Add('FileDO share = FileDO op calls / (FileDO op calls + native-pattern calls). A call with both counts on both sides.')
    $o.Add('')
    $o.Add('## MCP calls and question-only calls')
    $o.Add('')
    $o.Add('A question-only call only asks what FileDO can do (help, commands, can, version, a bare `filedo`). Both shares are of all FileDO calls (shell calls that run `filedo` and MCP calls).')
    $o.Add('')
    $o.Add('| Window | Window by count: asked / found | All FileDO calls | MCP calls | MCP share | Question-only calls | Question-only share |')
    $o.Add('| --- | --- | --- | --- | --- | --- | --- |')
    foreach ($w in $data.windows) {
        $any = Get-StatN $idx $w.name '*' '*' 'filedo-any'; $mc = Get-StatN $idx $w.name '*' '*' 'mcp'; $ask = Get-StatN $idx $w.name '*' '*' 'ask'
        $cnt = if ($w.lastN) { "$($w.lastN) / $($w.counted)" } else { '-' }
        $o.Add("| $($w.name) | $cnt | $any | $mc | $(Format-Pct $mc $any) | $ask | $(Format-Pct $ask $any) |")
    }
    $o.Add('')
    $o.Add('## Pieces')
    $o.Add('')
    $o.Add('| Window | Piece | FileDO calls | of them MCP | Native calls | FileDO share |')
    $o.Add('| --- | --- | --- | --- | --- | --- |')
    foreach ($w in $data.windows) {
        foreach ($pc in [AdoptionScan]::Pieces) {
            $pf = Get-StatN $idx $w.name '*' "piece:$pc" 'filedo'; $pn = Get-StatN $idx $w.name '*' "piece:$pc" 'native'
            $o.Add("| $($w.name) | $pc | $pf | $(Get-StatN $idx $w.name '*' "piece:$pc" 'mcp') | $pn | $(Format-Pct $pf ($pf + $pn)) |")
        }
    }
    $o.Add('')
    $o.Add('## Placebo check and the partial window')
    $o.Add('')
    $hA = $heads['A']; $hA1 = $heads['A1']; $hA2 = $heads['A2']; $hB = $heads['B']
    if ($hA -and $hA1 -and $hA2 -and $hB -and -not [double]::IsNaN($hA.Share) -and -not [double]::IsNaN($hB.Share) -and -not [double]::IsNaN($hA1.Share) -and -not [double]::IsNaN($hA2.Share)) {
        $placebo = [math]::Abs($hA2.Share - $hA1.Share)
        $change = $hB.Share - $hA.Share
        $bw = ($data.windows | Where-Object { $_.name -eq 'B' } | Select-Object -First 1)
        $o.Add("- Placebo: the two halves of window A differ by $(Format-Num $placebo) points of FileDO share. B against A differs by $(Format-Num $change) points.")
        if ([math]::Abs($change) -gt $placebo) {
            $o.Add('- B differs from A by more than the placebo split inside A. That is a difference worth reading, not yet an effect: B is short and its sample is small.')
        } else {
            $o.Add('- B differs from A by no more than the placebo split inside A. The difference cannot be told from drift; do not present it as an effect.')
        }
        $o.Add("- Window B is $($bw.hours) hours long. The agent-cost method asks for at least two weeks after a change; every figure for B is partial and needs the full window before it is quoted as a result.")
    } else {
        $o.Add('- The placebo check needs the windows A, A1, A2 and B with calls in each; one of them has none, so no statement about change is made.')
    }
    $o.Add('')

    foreach ($w in $data.windows) {
        $wn = $w.name
        $o.Add("## Window $wn ($($w.start) to $($w.end), $($w.hours) h)")
        $o.Add('')
        $tm = Get-StatN $idx $wn '*' '*' 'all-main'; $ts = Get-StatN $idx $wn '*' '*' 'all-sub'
        $fo = Get-StatN $idx $wn '*' 'filedo-other' 'filedo'; $fu = Get-StatN $idx $wn '*' 'filedo-unknown' 'filedo'
        $sc = Get-StatN $idx $wn '*' 'script' 'write'; $st = Get-StatN $idx $wn '*' 'script-text-edit' 'write'
        $o.Add("- Shell calls: main $tm, subagent $ts. FileDO calls with other verbs (the product's own tests, settings, status): $fo; with a word the table does not know: $fu.")
        $o.Add("- Throwaway scripts written with the Write tool into scratch or temp paths: $sc, of them only for text editing: $st.")
        $o.Add('')
        $o.Add('| Family | FileDO calls | Native calls | FileDO share | Fail FileDO | Fail FileDO without exit 1/2 | Fail native | Median ms FileDO | Median ms native | p90 ms FileDO | p90 ms native |')
        $o.Add('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
        foreach ($fam in [AdoptionScan]::Families) {
            $rf = $idx["$wn|*|$fam|filedo"]; $rn = $idx["$wn|*|$fam|native"]
            $nf = if ($rf) { [int64]$rf.n } else { 0 }; $nn = if ($rn) { [int64]$rn.n } else { 0 }
            $ff = if ($rf) { Format-Pct $rf.fail $rf.n } else { '-' }
            $ffv = if ($rf) { Format-Pct ($rf.fail - $rf.failVerdict) $rf.n } else { '-' }
            $fn = if ($rn) { Format-Pct $rn.fail $rn.n } else { '-' }
            $o.Add("| $fam | $nf | $nn | $(Format-Pct $nf ($nf + $nn)) | $ff | $ffv | $fn | $(Format-Ms $rf) | $(Format-Ms $rn) | $(Format-P90 $rf) | $(Format-P90 $rn) |")
        }
        $rf = $idx["$wn|*|*|filedo-op"]; $rn = $idx["$wn|*|*|native-any"]; $ra = $idx["$wn|*|*|all"]
        $o.Add("| all calls | $(if ($rf) { $rf.n } else { 0 }) | $(if ($rn) { $rn.n } else { 0 }) | $(Format-Pct (Get-StatN $idx $wn '*' '*' 'filedo-op') ((Get-StatN $idx $wn '*' '*' 'filedo-op') + (Get-StatN $idx $wn '*' '*' 'native-any'))) | $(if ($rf) { Format-Pct $rf.fail $rf.n } else { '-' }) | $(if ($rf) { Format-Pct ($rf.fail - $rf.failVerdict) $rf.n } else { '-' }) | $(if ($rn) { Format-Pct $rn.fail $rn.n } else { '-' }) | $(Format-Ms $rf) | $(Format-Ms $rn) | $(Format-P90 $rf) | $(Format-P90 $rn) |")
        $o.Add('')
        $o.Add("Median ms of all shell calls in the window: $(Format-Ms $ra), p90 $(Format-P90 $ra); hard failure rate of all shell calls: $(if ($ra) { Format-Pct $ra.fail $ra.n } else { '-' }).")
        $o.Add('')
        $ex = @($data.exitCodes | Where-Object { $_.window -eq $wn } | Sort-Object { [int]$_.code })
        if ($ex.Count -gt 0) {
            $o.Add('Exit codes of the FileDO operation calls (0 = success, -1 = failed with no exit code in the result): ' + (($ex | ForEach-Object { "$($_.code): $($_.n)" }) -join ', '))
            $o.Add('')
        }
        $dd = @($data.days | Where-Object { $_.window -eq $wn })
        if ($dd.Count -gt 0) {
            $o.Add('| Day | Shell calls | FileDO op calls | Native-pattern calls | FileDO share |')
            $o.Add('| --- | --- | --- | --- | --- |')
            foreach ($d in $dd) { $o.Add("| $($d.date) | $($d.calls) | $($d.filedoOp) | $($d.nativeAny) | $(Format-Pct $d.filedoOp ($d.filedoOp + $d.nativeAny)) |") }
            $first = @($dd | Where-Object { $_.filedoOp -gt 0 } | Select-Object -First 1)
            $o.Add('')
            $o.Add($(if ($first.Count -gt 0) { "First day with a FileDO operation call in this window: $($first[0].date)." } else { 'No FileDO operation call in this window.' }))
            $o.Add('')
        }
        $prj = @($data.stats | Where-Object { $_.window -eq $wn -and $_.project -ne '*' -and $_.family -eq '*' -and $_.way -eq 'all' } | Sort-Object { - [int64]$_.n } | Select-Object -First 12)
        if ($prj.Count -gt 0) {
            $o.Add('Projects by shell calls (top 12):')
            $o.Add('')
            $o.Add('| Project | Shell calls | FileDO op calls | Native-pattern calls | FileDO share | Fail all |')
            $o.Add('| --- | --- | --- | --- | --- | --- |')
            foreach ($p in $prj) {
                $pf = Get-StatN $idx $wn $p.project '*' 'filedo-op'; $pn = Get-StatN $idx $wn $p.project '*' 'native-any'
                $o.Add("| $($p.project) | $($p.n) | $pf | $pn | $(Format-Pct $pf ($pf + $pn)) | $(Format-Pct $p.fail $p.n) |")
            }
            $o.Add('')
            $o.Add('The same projects per family, as FileDO calls / native calls (failures and times per project and family are in adoption.json):')
            $o.Add('')
            $o.Add('| Project | ' + ([AdoptionScan]::Families -join ' | ') + ' |')
            $o.Add('| --- |' + (' --- |' * [AdoptionScan]::Families.Length))
            foreach ($p in $prj) {
                $cells = foreach ($fam in [AdoptionScan]::Families) { "$(Get-StatN $idx $wn $p.project $fam 'filedo')/$(Get-StatN $idx $wn $p.project $fam 'native')" }
                $o.Add("| $($p.project) | $($cells -join ' | ') |")
            }
            $o.Add('')
        }
    }

    if ($BaselinePath) {
        $o.Add('## Against the baseline run')
        $o.Add('')
        $b = Get-Content -LiteralPath $BaselinePath -Raw | ConvertFrom-Json
        $bidx = New-StatIndex $b
        $o.Add("Earlier run generated $($b.generatedAt) (build $($b.build)).")
        $o.Add('')
        $o.Add('| Run | Window | From | To | Hours | Shell calls | FileDO op calls | Native-pattern calls | FileDO share | Fail FileDO | Fail native |')
        $o.Add('| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |')
        foreach ($w in $b.windows) {
            $h = Get-Headline $bidx $w.name
            $o.Add("| baseline | $($w.name) | $($w.start) | $($w.end) | $($w.hours) | $($h.Calls) | $($h.FiledoOp) | $($h.NativeAny) | $(Format-NumPct $h.Share) | $(Format-NumPct $h.FailFiledo) | $(Format-NumPct $h.FailNative) |")
        }
        foreach ($w in $data.windows) {
            $h = $heads[$w.name]
            $o.Add("| this run | $($w.name) | $($w.start) | $($w.end) | $($w.hours) | $($h.Calls) | $($h.FiledoOp) | $($h.NativeAny) | $(Format-NumPct $h.Share) | $(Format-NumPct $h.FailFiledo) | $(Format-NumPct $h.FailNative) |")
        }
        $o.Add('')
    }

    [IO.File]::WriteAllText($mdPath, (($o -join "`r`n") + "`r`n"), $enc)
    [pscustomobject]@{ Json = $jsonPath; Markdown = $mdPath }
}

function Invoke-Measure {
    param([string]$StoreRoot, [string[]]$Spec, [string]$Dir, [string]$BaselinePath, [string]$BuildStamp)
    # A root that holds .jsonl files itself is one project; otherwise each first-level folder is a project.
    $ByProject = -not @(Get-FileDoListing -Path $StoreRoot -Name '*.jsonl').Count
    $wins = ConvertTo-WindowSpec -Spec $Spec
    $json = [AdoptionScan]::Scan($StoreRoot, $wins, $ByProject, $BuildStamp)
    Write-AdoptionReport -Json $json -Dir $Dir -BaselinePath $BaselinePath
}

# ---------------------------------------------------------------- self-test
function Invoke-SelfTest {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $fails = New-Object System.Collections.Generic.List[string]
    $cases = @(
        @('filedo copy a b --json', 'f:copy'),
        @('Copy-Item a b', 'n:copy'),
        @('cp a b', 'n:copy'),
        @('filedo compare a b --strict --by-hash', 'f:verify'),
        @('Get-FileHash x -Algorithm SHA256', 'n:verify'),
        @('& filedo list C:\x --sort size', 'f:browse'),
        @('Get-ChildItem C:\x -Recurse', 'n:browse'),
        @('ls -la', 'n:browse'),
        @('filedo replace-text a.txt --old-file o --new-file n', 'f:text-edit'),
        @('(Get-Content a.txt) -replace ''x'',''y'' | Set-Content a.txt', 'n:text-edit'),
        @('sed -i ''s/a/b/'' f', 'n:text-edit'),
        @('filedo text-info a.txt --only-issues', 'f:text-check'),
        @('[IO.File]::ReadAllBytes($p)', 'n:text-check'),
        @('filedo wait x --exists --timeout 5s', 'f:wait'),
        @('Start-Sleep -Seconds 5', 'n:wait'),
        @('filedo query system --json', 'f:system-query'),
        @('Get-CimInstance Win32_Processor', 'n:system-query'),
        @('filedo delete x --yes', 'f:delete-move'),
        @('Remove-Item x -Recurse', 'n:delete-move'),
        @('rm -rf x', 'n:delete-move'),
        @('filedo backup a b', 'f:archive-backup'),
        @('Compress-Archive a b.zip', 'n:archive-backup'),
        @('filedo copy a b; Copy-Item c d', 'f:copy'),
        @('filedo copy a b; Remove-Item c', 'f:copy,n:delete-move'),
        @('git commit -m "filedo copy fix"', ''),
        @('cd P:\WINDOWS\FileDo; go test ./...', ''),
        @('go build -o filedo.exe ./cmd/filedo', ''),
        @('git mv a b', ''),
        @('rg -n foo src', ''),
        @('filedo speed D:', 'other'),
        @('filedo C:\x\a.txt info --json', 'f:browse'),
        @('.\filedo.exe hash a --algo md5', 'f:verify'),
        @('P:\WINDOWS\FileDo\dist\bin\filedo.exe sizes C:\x', 'f:browse,pf:disk-size'),
        @('filedo frobnicate x', 'unknown'),
        @('filedo --json', 'other'),
        @('filedo commands --json', 'ask'),
        @('filedo copy --help', 'ask'),
        @('filedo help copy', 'ask'),
        @('filedo can copy', 'ask'),
        @('filedo', 'ask'),
        @('filedo copy help.txt d', 'f:copy'),
        @('filedo list C:\x --name *.go', 'f:browse,pf:name-search'),
        @('filedo query past processes --last 1h', 'f:system-query,pf:past-events'),
        @('filedo holders a.txt', 'f:system-query,pf:admin-question'),
        @('Get-ChildItem C:\x -Recurse -Filter *.go', 'n:browse,pn:name-search'),
        @('du -sh .', 'n:browse,pn:disk-size'),
        @('Get-WinEvent -LogName System', 'pn:past-events'),
        @('Start-Process pwsh -Verb RunAs', 'pn:admin-question')
    )
    foreach ($c in $cases) {
        $got = [AdoptionScan]::Signature($c[0])
        if ($got -ne $c[1]) { $fails.Add("classify: '$($c[0])' expected '$($c[1])' got '$got'") }
    }

    # every top-level verb of the command manifest must be known to the classification
    $manifestPath = Join-Path $repoRoot 'docs/cli-commands.json'
    $verbCount = 0
    if (Test-FileDoPath -Path $manifestPath) {
        $m = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
        $names = New-Object System.Collections.Generic.List[string]
        foreach ($c in $m.commands) { $names.Add([string]$c.name) }
        foreach ($f in $m.families) { foreach ($op in $f.operations) { $names.Add([string]$op.name) } }
        foreach ($n in $names) {
            $w = ($n.Trim() -split '\s+')[0]
            if ($w -match '^[a-z][a-z0-9-]*$') {
                $verbCount++
                if (-not [AdoptionScan]::IsKnownVerb($w)) { $fails.Add("manifest verb '$w' is not known to the classification (add it as an agent operation or an other verb)") }
            }
        }
    } else { $fails.Add('docs/cli-commands.json not found') }

    # synthetic store
    $tmp = Join-Path $repoRoot 'temp/FILEDO-0355/selftest-store'
    Remove-FileDoItem -Path $tmp -Permanent
    New-FileDoDirectory -Path (Join-Path $tmp 'p--WINDOWS-ProjA/s1/subagents')
    New-FileDoDirectory -Path (Join-Path $tmp 'p--WEB-ProjB')
    $marker = 'SECRET-MARKER-ZX81'
    function New-Use { param($Id, $Tool, $Ts, $Cmd) ('{"parentUuid":null,"type":"assistant","timestamp":"' + $Ts + '","message":{"role":"assistant","content":[{"type":"tool_use","id":"' + $Id + '","name":"' + $Tool + '","input":{"command":' + ($Cmd | ConvertTo-Json -Compress) + '}}]}}') }
    function New-Res { param($Id, $Ts, $Err, $Text) ('{"parentUuid":"u","type":"user","timestamp":"' + $Ts + '","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"' + $Id + '","content":' + ($Text | ConvertTo-Json -Compress) + $(if ($Err) { ',"is_error":true' } else { '' }) + '}]}}') }
    $writeUse = '{"parentUuid":null,"type":"assistant","timestamp":"2026-12-14T10:00:09.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t4","name":"Write","input":{"file_path":"C:\\Users\\x\\AppData\\Local\\Temp\\claude\\scratchpad\\fix.ps1","content":"$t = Get-Content a; $t -replace ''x'',''y'' | Set-Content a # ' + $marker + '"}}]}}'
    $blob = '{"type":"api-request-blob","x":{"type":"tool_use","id":"tz","name":"Bash","input":{"command":"filedo copy z z"}}}'
    $s1 = @(
        (New-Use 't1' 'Bash' '2026-12-14T10:00:00.000Z' "filedo copy a b --json # $marker"),
        (New-Res 't1' '2026-12-14T10:00:02.000Z' $false 'ok'),
        (New-Use 't2' 'PowerShell' '2026-12-14T10:00:03.000Z' "Copy-Item a b # $marker"),
        (New-Res 't2' '2026-12-14T10:00:07.000Z' $true "Exit code 1`n$marker"),
        (New-Use 't3' 'PowerShell' '2026-12-14T10:00:08.000Z' 'filedo compare a b --strict'),
        (New-Res 't3' '2026-12-14T10:00:09.000Z' $true "Exit code 1`nDIFFERS"),
        $writeUse, $blob
    )
    $mcpUse = '{"parentUuid":null,"type":"assistant","timestamp":"2026-12-14T12:30:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t7","name":"mcp__filedo__sizes","input":{"path":"C:\\' + $marker + '"}}]}}'
    $enc = New-Object System.Text.UTF8Encoding($false)
    [IO.File]::WriteAllLines((Join-Path $tmp 'p--WINDOWS-ProjA/s1.jsonl'), $s1, $enc)
    [IO.File]::WriteAllLines((Join-Path $tmp 'p--WINDOWS-ProjA/s2.jsonl'), @($s1[0], $s1[1]), $enc)
    [IO.File]::WriteAllLines((Join-Path $tmp 'p--WINDOWS-ProjA/s1/subagents/agent-1.jsonl'), @(
            (New-Use 't5' 'Bash' '2026-12-14T11:00:00.000Z' 'Start-Sleep -Seconds 1'),
            (New-Res 't5' '2026-12-14T11:00:01.000Z' $false 'ok')), $enc)
    [IO.File]::WriteAllLines((Join-Path $tmp 'p--WEB-ProjB/s3.jsonl'), @(
            (New-Use 't6' 'Bash' '2026-12-14T12:00:00.000Z' 'ls'),
            (New-Res 't6' '2026-12-14T12:00:01.000Z' $false 'ok'),
            $mcpUse,
            (New-Res 't7' '2026-12-14T12:30:01.000Z' $false 'ok'),
            (New-Use 't8' 'Bash' '2026-12-14T12:40:00.000Z' "filedo commands --json # $marker"),
            (New-Res 't8' '2026-12-14T12:40:01.000Z' $false 'ok')), $enc)
    $outT = Join-Path $repoRoot 'temp/FILEDO-0355/selftest-out'
    Remove-FileDoItem -Path $outT -Permanent
    $res = Invoke-Measure -StoreRoot $tmp -Spec @('T=2026-12-13T00:00,2026-12-16T00:00;A=2026-12-13T00:00,2026-12-14T00:00', 'A1=2026-12-13T00:00,2026-12-13T12:00', 'A2=2026-12-13T12:00,2026-12-14T00:00', 'B=2026-12-14T00:00,2026-12-16T00:00') -Dir $outT -BaselinePath '' -BuildStamp 'selftest'
    $d = Get-Content -LiteralPath $res.Json -Raw | ConvertFrom-Json
    $ix = New-StatIndex $d
    function Assert-Count { param($Name, $Got, $Want) if ($Got -ne $Want) { $fails.Add("store: $Name expected $Want got $Got") } }
    Assert-Count 'shell calls' (Get-StatN $ix 'T' '*' '*' 'all') 7
    Assert-Count 'main calls' (Get-StatN $ix 'T' '*' '*' 'all-main') 6
    Assert-Count 'sub calls' (Get-StatN $ix 'T' '*' '*' 'all-sub') 1
    Assert-Count 'filedo op calls' (Get-StatN $ix 'T' '*' '*' 'filedo-op') 3
    Assert-Count 'native calls' (Get-StatN $ix 'T' '*' '*' 'native-any') 3
    Assert-Count 'copy filedo' (Get-StatN $ix 'T' '*' 'copy' 'filedo') 1
    Assert-Count 'copy native' (Get-StatN $ix 'T' '*' 'copy' 'native') 1
    Assert-Count 'verify filedo' (Get-StatN $ix 'T' '*' 'verify' 'filedo') 1
    Assert-Count 'wait native' (Get-StatN $ix 'T' '*' 'wait' 'native') 1
    Assert-Count 'browse native' (Get-StatN $ix 'T' '*' 'browse' 'native') 1
    Assert-Count 'scripts' (Get-StatN $ix 'T' '*' 'script' 'write') 1
    Assert-Count 'text-edit scripts' (Get-StatN $ix 'T' '*' 'script-text-edit' 'write') 1
    $tw = @($d.windows | Where-Object { $_.name -eq 'T' })[0]
    Assert-Count 'sessions with a FileDO op' $tw.sessionsFiledo 2
    Assert-Count 'sessions main' $tw.sessionsMain 2
    Assert-Count 'sessions sub' $tw.sessionsSub 1
    Assert-Count 'project ProjA calls' (Get-StatN $ix 'T' 'ProjA' '*' 'all') 4
    Assert-Count 'project ProjB calls' (Get-StatN $ix 'T' 'ProjB' '*' 'all') 3
    Assert-Count 'mcp calls' (Get-StatN $ix 'T' '*' '*' 'mcp') 1
    Assert-Count 'question-only calls' (Get-StatN $ix 'T' '*' '*' 'ask') 1
    Assert-Count 'disk-size piece by MCP' (Get-StatN $ix 'T' '*' 'piece:disk-size' 'mcp') 1
    $lr = Invoke-Measure -StoreRoot $tmp -Spec @('L=last:3,2026-12-16T00:00') -Dir (Join-Path $outT 'by-count') -BaselinePath '' -BuildStamp 'selftest'
    $ld = Get-Content -LiteralPath $lr.Json -Raw | ConvertFrom-Json
    Assert-Count 'window by count: calls' (Get-StatN (New-StatIndex $ld) 'L' '*' '*' 'all') 3
    Assert-Count 'window by count: counted' $ld.windows[0].counted 3
    $vf = $ix['T|*|verify|filedo']
    if (-not $vf -or $vf.fail -ne 1 -or $vf.failVerdict -ne 1) { $fails.Add('store: the compare call should fail once as a verdict (exit 1)') }
    $cn = $ix['T|*|copy|native']
    if (-not $cn -or $cn.fail -ne 1 -or $cn.failVerdict -ne 1) { $fails.Add('store: the Copy-Item call should fail once') }
    $cf = $ix['T|*|copy|filedo']
    if (-not $cf -or $cf.timed -ne 1 -or $cf.medianMs -ne 2000) { $fails.Add("store: the filedo copy call should be timed 2000 ms, got '$(if ($cf) { $cf.medianMs })'") }
    $ec = @($d.exitCodes | Where-Object { $_.window -eq 'T' } | Sort-Object { [int]$_.code } | ForEach-Object { "$($_.code):$($_.n)" }) -join ','
    if ($ec -ne '0:2,1:1') { $fails.Add("store: exit codes of FileDO calls expected '0:2,1:1' got '$ec'") }
    if ($d.duplicateCallsDropped -lt 1) { $fails.Add('store: the replayed call in the forked session was not dropped') }
    foreach ($f in @($res.Json, $res.Markdown)) {
        $txt = Get-Content -LiteralPath $f -Raw
        if ($txt.Contains($marker)) { $fails.Add("privacy: marker found in $(Split-Path $f -Leaf)") }
        if ($txt -match '(?i)Copy-Item|Start-Sleep|filedo copy a b') { $fails.Add("privacy: command text found in $(Split-Path $f -Leaf)") }
    }
    $md = Get-Content -LiteralPath $res.Markdown -Raw
    foreach ($h in @('## Headline', '## Placebo check and the partial window', '## Window T', '## Window B')) {
        if (-not $md.Contains($h)) { $fails.Add("report: heading '$h' missing") }
    }
    Remove-FileDoItem -Path (Join-Path $repoRoot 'temp/FILEDO-0355/selftest-store') -Permanent
    Remove-FileDoItem -Path $outT -Permanent

    $sw.Stop()
    if ($fails.Count -gt 0) {
        foreach ($f in $fails) { Write-Host "FAIL $f" }
        Write-Host "measure-agent-adoption selftest: FAIL ($($fails.Count) problem(s), $([math]::Round($sw.Elapsed.TotalSeconds,1)) s)"
        return 1
    }
    Write-Host "measure-agent-adoption selftest: PASS ($($cases.Count) classification cases, $verbCount manifest verbs, synthetic store, privacy marker; $([math]::Round($sw.Elapsed.TotalSeconds,1)) s)"
    return 0
}

try {
    if ($SelfTest) { exit (Invoke-SelfTest) }
    if (-not (Test-FileDoPath -Path $Root)) { Write-Host "measure-agent-adoption: transcript store not found: $Root"; exit 2 }
    if (-not @(Get-FileDoListing -Path $Root -Type dir).Count) { Write-Host "measure-agent-adoption: transcript store is empty: $Root"; exit 2 }
    if ([string]::IsNullOrWhiteSpace($OutDir)) {
        $OutDir = Join-Path $repoRoot ("temp/evidence/agent-adoption-" + (Get-Date -Format 'yyyyMMdd-HHmmss'))
    }
    if ($Baseline -and -not (Test-FileDoPath -Path $Baseline)) { Write-Host "measure-agent-adoption: baseline file not found: $Baseline"; exit 2 }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $res = Invoke-Measure -StoreRoot $Root -Spec $Window -Dir $OutDir -BaselinePath $Baseline -BuildStamp $Build
    $sw.Stop()
    Write-Host "measure-agent-adoption: done in $([math]::Round($sw.Elapsed.TotalSeconds,1)) s"
    Write-Host "  json: $($res.Json)"
    Write-Host "  md:   $($res.Markdown)"
    exit 0
} catch {
    Write-Host "measure-agent-adoption: error: $($_.Exception.Message)"
    exit 1
}
