#!/usr/bin/env python3
"""Writes schemas/v1/*.schema.json. The shared definitions live here once; each schema is self-contained so any
JSON Schema 2020-12 validator reads it without resolving other files. Run: python3 scripts/gen/schemas.py"""
import json, os, copy

BASE = "https://github.com/githubnext/hive-extensions/schemas/v1/"
SEG = r"[a-z][a-z0-9]*(-[a-z0-9]+)*"
D = {
  "publisher": {"type": "string", "pattern": f"^{SEG}$", "maxLength": 39,
                "description": "Lowercase letters, digits and single hyphens; starts with a letter."},
  "name": {"type": "string", "pattern": f"^{SEG}$", "maxLength": 64,
           "description": "The extension's manifest id: lowercase letters, digits and single hyphens."},
  "id": {"type": "string", "pattern": f"^{SEG}/{SEG}$", "maxLength": 104, "description": "publisher/name"},
  "legacyId": {"type": "string", "pattern": f"^([a-z][a-z0-9-]{{0,63}}|{SEG}/{SEG})$",
               "description": "A flat Hive store id (\"design\") or an earlier scoped id."},
  "semver": {"type": "string", "maxLength": 64,
             "pattern": r"^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$",
             "description": "Semantic version without build metadata."},
  "commit": {"type": "string", "pattern": "^[0-9a-f]{40}$", "description": "A full 40-hex git commit."},
  "sha256": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
  "api": {"type": "string", "pattern": r"^[1-9][0-9]*(\.(0|[1-9][0-9]*))?$"},
  "repo": {"type": "string", "pattern": r"^https://[a-z0-9.-]+(/[A-Za-z0-9._-]+){2,}$", "maxLength": 200,
           "description": "An https repository URL, no trailing slash or .git."},
  "relpath": {"type": "string", "maxLength": 200, "pattern": r"^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$",
              "not": {"pattern": r"(^|/)\.\.?(/|$)"}, "description": "A relative path inside the repository."},
  "login": {"type": "string", "pattern": r"^[A-Za-z0-9](-?[A-Za-z0-9]){0,38}$", "description": "A GitHub login."},
  "date": {"type": "string", "pattern": r"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
  "datetime": {"type": "string", "format": "date-time"},
  "platform": {"enum": ["any", "darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"]},
  "power": {"enum": ["normal", "sensitive", "risky"]},
  "stability": {"enum": ["stable", "preview", "kernel-only"]},
  "text": {"type": "string", "minLength": 1, "maxLength": 2000, "pattern": r"\S"},
  "url": {"type": "string", "pattern": r"^https://", "maxLength": 400},
  "keyId": {"type": "string", "pattern": "^[0-9a-f]{16}$"},
  "alg": {"type": "string", "pattern": r"^[a-z0-9]+(-[a-z0-9]+)*$", "maxLength": 32,
          "description": "A signature algorithm (\"ed25519\"); omitted, the key's. A client skips ones it doesn't know."},
  "sigBytes": {"type": "string", "pattern": r"^[A-Za-z0-9+/]+={0,2}$", "maxLength": 8192, "description": "base64 (standard, padded)"},
  "signature": {"type": "object", "additionalProperties": False, "required": ["keyId", "sig"],
                "properties": {"keyId": {"$ref": "#/$defs/keyId"}, "alg": {"$ref": "#/$defs/alg"},
                               "sig": {"$ref": "#/$defs/sigBytes"}}},
  "review": {"type": "object", "additionalProperties": False, "required": ["by", "commit", "date"],
             "description": "A registry reviewer's sign-off on exactly this commit.",
             "properties": {"by": {"type": "array", "minItems": 1, "uniqueItems": True, "items": {"$ref": "#/$defs/login"}},
                            "commit": {"$ref": "#/$defs/commit"}, "date": {"$ref": "#/$defs/date"},
                            "notes": {"$ref": "#/$defs/text"}}},
  "severity": {"enum": ["malicious", "vulnerable", "broken", "withdrawn"]},
  "action": {"enum": ["disable", "warn"]},
}

def schema(fname, title, desc, body, defs):
  s = {"$schema": "https://json-schema.org/draft/2020-12/schema", "$id": BASE + fname, "title": title,
       "description": desc}
  s.update(body)
  need = set()
  def walk(o):
    if isinstance(o, dict):
      for k, v in o.items():
        if k == "$ref" and v.startswith("#/$defs/"):
          n = v[len("#/$defs/"):]
          if n not in need:
            need.add(n); walk(D[n])
        else:
          walk(v)
    elif isinstance(o, list):
      for v in o: walk(v)
  walk(body)
  s["$defs"] = {k: copy.deepcopy(D[k]) for k in sorted(need)}
  return s

def obj(required, props, **kw):
  o = {"type": "object", "additionalProperties": False, "required": required, "properties": props}
  o.update(kw); return o

R = lambda n: {"$ref": f"#/$defs/{n}"}
arr = lambda items, **kw: dict({"type": "array", "items": items}, **kw)

out = {}
out["publisher.schema.json"] = schema("publisher.schema.json", "Publisher",
  "publishers/<id>.json: who may publish under a publisher scope and from which repositories.",
  obj(["id", "displayName", "firstParty", "maintainers", "sources"], {
    "$schema": {"type": "string"},
    "id": R("publisher"), "displayName": {"type": "string", "minLength": 1, "maxLength": 80},
    "firstParty": {"type": "boolean", "description": "Only the hive publisher is first-party."},
    "maintainers": arr(R("login"), minItems=1, uniqueItems=True),
    "sources": arr({"type": "string", "pattern": r"^https://[a-z0-9.-]+/[A-Za-z0-9._-]+/$"}, minItems=1, uniqueItems=True,
                   description="Repository URL prefixes (an owner, ending in /) its extensions may build from."),
    "contact": R("url")}), D)

build = {"oneOf": [
  obj(["kind"], {"kind": {"const": "script"}}, description="No compile step: the folder is archived as is, for platform any."),
  obj(["kind", "go", "main", "output"], {
    "kind": {"const": "go"},
    "go": {"type": "string", "pattern": r"^1\.[0-9]+\.[0-9]+$", "description": "Exact Go toolchain, e.g. 1.27.4."},
    "module": R("relpath"),
    "main": {"type": "string", "pattern": r"^\.(/[A-Za-z0-9._-]+)*$", "description": "Main package, relative to module."},
    "output": R("relpath")},
    description="Compiled with CGO off for darwin-arm64, darwin-amd64, linux-amd64 and linux-arm64.")]}

out["record.schema.json"] = schema("record.schema.json", "Extension record",
  "extensions/<publisher>/<name>.json: one curated extension, its pinned source and every version the registry builds.",
  obj(["id", "source", "build", "versions"], {
    "$schema": {"type": "string"},
    "id": R("id"), "displayName": {"type": "string", "minLength": 1, "maxLength": 80},
    "formerly": arr(R("legacyId"), uniqueItems=True),
    "homepage": R("url"),
    "source": obj(["repo"], {"repo": R("repo"), "path": R("relpath")}),
    "build": build,
    "versions": arr(obj(["version", "commit"], {
      "version": R("semver"), "commit": R("commit"),
      "escalation": {"$ref": "#/$defs/text", "description": "Why this version asks for more than the one before."},
      "review": R("review")}), minItems=1, description="Oldest first; append-only once published.")}), D)

out["revocation.schema.json"] = schema("revocation.schema.json", "Revocation file",
  "revocations/<publisher>/<name>.json: versions pulled from an extension. Merged revocations publish without a build.",
  obj(["id", "revocations"], {
    "$schema": {"type": "string"},
    "id": R("id"),
    "revocations": arr(obj(["versions", "severity", "action", "reason", "revoked"], {
      "versions": arr({"anyOf": [R("semver"), {"const": "*"}]}, minItems=1, uniqueItems=True),
      "severity": R("severity"), "action": R("action"), "reason": R("text"), "revoked": R("date"),
      "advisory": R("url")}), minItems=1)}), D)

out["policy.schema.json"] = schema("policy.schema.json", "Registry policy",
  "policy/registry.json: reviewers, reserved scopes and limits. Changes need registry admins (CODEOWNERS).",
  obj(["reviewers", "reservedPublishers", "scriptInterpreters", "limits", "revokedTTLDays"], {
    "$schema": {"type": "string"},
    "reviewers": arr(R("login"), minItems=1, uniqueItems=True),
    "reservedPublishers": arr(R("publisher"), uniqueItems=True),
    "scriptInterpreters": arr({"type": "string", "pattern": "^[a-z0-9]+$"}, uniqueItems=True),
    "limits": obj(["maxArchiveBytes", "maxFiles", "maxFileBytes"], {
      "maxArchiveBytes": {"type": "integer", "minimum": 1}, "maxFiles": {"type": "integer", "minimum": 1},
      "maxFileBytes": {"type": "integer", "minimum": 1}}),
    "revokedTTLDays": {"type": "integer", "minimum": 1, "maximum": 30}}), D)

out["keys.schema.json"] = schema("keys.schema.json", "Registry keyset",
  "keys/registry.json: the registry's Ed25519 public keys. Hive compiles this in; it never trusts keys from an index.",
  obj(["keys"], {
    "$schema": {"type": "string"},
    "keys": arr(obj(["id", "algorithm", "publicKey", "roles", "status", "created"], {
      "id": R("keyId"), "algorithm": {"const": "ed25519"},
      "publicKey": {"type": "string", "pattern": r"^[A-Za-z0-9+/]{43}=$"},
      "roles": arr({"enum": ["artifact", "index", "revoked"]}, minItems=1, uniqueItems=True),
      "status": {"enum": ["active", "retired", "revoked"]}, "created": R("datetime"),
      "comment": {"type": "string", "maxLength": 200}}))}), D)

used = obj(["name", "power", "stability"], {"name": {"type": "string"}, "power": R("power"),
            "stability": R("stability"), "why": {"type": "string"}})
caps = obj(["power", "permissions", "used"], {"power": R("power"), "permissions": arr({"type": "string"}),
           "used": arr(used)})
out["index.schema.json"] = schema("index.schema.json", "Registry index v1",
  "v1/index.json: every curated extension and its signed, source-built artifacts. Signed by index.json.sig. Clients ignore unknown fields.",
  obj(["format", "serial", "generated", "registry", "extensions"], {
    "format": {"const": "hive-extensions/index/v1"}, "serial": {"type": "integer", "minimum": 1},
    "generated": R("datetime"), "registry": {"type": "string"},
    "extensions": arr(obj(["id", "publisher", "name", "firstParty", "displayName", "source", "latest", "versions"], {
      "id": R("id"), "publisher": R("publisher"), "name": R("name"),
      "formerly": arr(R("legacyId")), "firstParty": {"type": "boolean"},
      "displayName": {"type": "string"}, "description": {"type": "string"}, "homepage": R("url"),
      "source": obj(["repo"], {"repo": R("repo"), "path": R("relpath")}),
      "latest": {"anyOf": [R("semver"), {"const": ""}]},
      "versions": arr(obj(["version", "api", "kind", "commit", "published", "manifestSha256", "manifest", "capabilities", "artifacts"], {
        "version": R("semver"), "api": R("api"), "kind": {"enum": ["script", "go"]}, "commit": R("commit"),
        "published": R("datetime"), "review": R("review"), "manifestSha256": R("sha256"),
        "manifest": {"type": "object"}, "capabilities": caps,
        "capabilityDiff": obj(["from", "escalates"], {"from": R("semver"), "added": arr(used),
                              "removed": arr({"type": "string"}), "permissionsAdded": arr({"type": "string"}),
                              "escalates": {"type": "boolean"}}),
        "escalation": R("text"), "revoked": {"type": "boolean"},
        "artifacts": arr(obj(["platform", "url", "size", "sha256", "signature"], {
          "platform": R("platform"), "url": R("url"), "size": {"type": "integer", "minimum": 1},
          "sha256": R("sha256"), "signature": R("signature"),
          "signatures": arr(R("signature"), minItems=1,
                            description="More signatures of the statement, by other keys or algorithms (dual signing).")}),
          minItems=1)}), minItems=1)}))}), D)

out["revoked.schema.json"] = schema("revoked.schema.json", "Revocation list v1",
  "v1/revoked.json: pulled versions and keys. Signed by revoked.json.sig, refreshed daily; past expires a client installs nothing new.",
  obj(["format", "serial", "generated", "expires", "revocations"], {
    "format": {"const": "hive-extensions/revoked/v1"}, "serial": {"type": "integer", "minimum": 1},
    "generated": R("datetime"), "expires": R("datetime"),
    "revocations": arr(obj(["id", "versions", "severity", "action", "reason", "revoked"], {
      "id": R("id"), "versions": arr({"anyOf": [R("semver"), {"const": "*"}]}, minItems=1),
      "sha256": arr(R("sha256")), "severity": R("severity"), "action": R("action"), "reason": R("text"),
      "revoked": R("date"), "advisory": R("url")})),
    "revokedKeys": arr(R("keyId"))}), D)

out["signature.schema.json"] = schema("signature.schema.json", "Detached signature",
  "v1/index.json.sig and v1/revoked.json.sig: signatures over the exact bytes of the document: one (keyId, alg, sig), "
  "as v1 began, and any more in signatures. A client needs one it verifies and skips algorithms it doesn't know.",
  {"type": "object", "additionalProperties": False,
   "properties": {"keyId": R("keyId"), "alg": R("alg"), "sig": R("sigBytes"),
                  "signatures": arr(R("signature"), minItems=1)},
   "dependentRequired": {"keyId": ["sig"], "sig": ["keyId"], "alg": ["sig"]},
   "anyOf": [{"required": ["sig"]}, {"required": ["signatures"]}]}, D)

here = os.path.join(os.path.dirname(__file__), "..", "..", "schemas", "v1")
for n, s in out.items():
  with open(os.path.join(here, n), "w") as f:
    json.dump(s, f, indent=2); f.write("\n")
print("wrote", len(out), "schemas")
