#!/usr/bin/env python3
"""Cut the schemas that the manifests need out of Kubernetes' own OpenAPI file.

  extract_schema.py SWAGGER > k8s-schema.json

SWAGGER is api/openapi-spec/swagger.json of the Go module k8s.io/kubernetes at
VERSION, which `go mod download k8s.io/kubernetes@VERSION` fetches and verifies.
Descriptions are left out; nothing else is changed. Kubernetes is under the
Apache License 2.0 (LICENSE-kubernetes beside this file).
"""
import hashlib
import json
import sys

VERSION = "v1.36.5"
SHA256 = "dcede2063da1d7ad62ecb5af8adb6d7fabd0b52385a7fa0048afb491dac90450"
KINDS = {"v1": ["Namespace", "ServiceAccount", "ConfigMap", "PersistentVolume", "PersistentVolumeClaim"],
         "apps/v1": ["DaemonSet", "Deployment"], "storage.k8s.io/v1": ["CSIDriver"]}
KEEP = ("type", "format", "properties", "required", "items", "additionalProperties", "$ref", "enum")


def cut(node):
    out = {}
    for key in KEEP:
        if key not in node:
            continue
        value = node[key]
        if key == "properties":
            value = {name: cut(child) for name, child in value.items()}
        elif key in ("items", "additionalProperties") and isinstance(value, dict):
            value = cut(value)
        elif key == "$ref":
            value = value.removeprefix("#/definitions/")
        out[key] = value
    return out


def refs(node):
    if isinstance(node, dict):
        if isinstance(node.get("$ref"), str):
            yield node["$ref"]
        for child in node.values():
            yield from refs(child)


def main():
    raw = open(sys.argv[1], "rb").read()
    if hashlib.sha256(raw).hexdigest() != SHA256:
        sys.exit("not the pinned file")
    all_definitions = json.loads(raw)["definitions"]
    kinds, todo = {}, []
    for name, d in all_definitions.items():
        for gvk in d.get("x-kubernetes-group-version-kind", []):
            version = (gvk["group"] + "/" if gvk["group"] else "") + gvk["version"]
            if gvk["kind"] in KINDS.get(version, []):
                kinds[version + " " + gvk["kind"]] = name
                todo.append(name)
    definitions = {}
    while todo:
        name = todo.pop()
        if name not in definitions:
            definitions[name] = cut(all_definitions[name])
            todo += refs(definitions[name])
    json.dump({"source": f"k8s.io/kubernetes@{VERSION}/api/openapi-spec/swagger.json", "source_sha256": SHA256,
               "license": "Apache-2.0", "changes": "definitions selected, descriptions removed (extract_schema.py)",
               "kinds": kinds, "definitions": definitions}, sys.stdout, indent=0, sort_keys=True)
    print()


main()
