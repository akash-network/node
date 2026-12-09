#!/usr/bin/env python3
"""Provision the same pinned Cosmos-KMS integration on a developer host and CI."""

import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import time

from results import require_passes


ROOT = Path(__file__).resolve().parents[3]
KMS_COMMIT = "e3dbb2736910f0f07de71d618238928bf706df88"
LOCALSTACK = "localstack/localstack:4.14.0@sha256:3ebc37595918b8accb852f8048fef2aff047d465167edd655528065b07bc364a"
EXPECTED = [
    "TestRemoteAgainstKMS",
    "TestRemoteAgainstKMS/secp",
    "TestRemoteAgainstKMS/secp-eth",
]


def main():
    for tool in ("docker", "git", "go", "openssl", "aws"):
        if not shutil.which(tool):
            raise RuntimeError(f"missing {tool}; see tests/e2e/reporter/README.md")
    cache = ROOT / ".cache/tests"
    cache.mkdir(parents=True, exist_ok=True)
    run = Path(tempfile.mkdtemp(prefix="reporter-kms-", dir=cache))
    private = run / "private"
    private.mkdir(mode=0o700)
    temporary = private / "tmp"
    temporary.mkdir()
    env = {
        **os.environ,
        "TMPDIR": str(temporary),
        "GOWORK": "off",
        "AWS_ACCESS_KEY_ID": "test",
        "AWS_SECRET_ACCESS_KEY": "test",
        "AWS_REGION": "us-east-1",
        "AWS_DEFAULT_REGION": "us-east-1",
        "AWS_EC2_METADATA_DISABLED": "true",
        "AWS_PAGER": "",
        "AWS_CONFIG_FILE": str(private / "no-aws-config"),
        "AWS_SHARED_CREDENTIALS_FILE": str(private / "no-aws-credentials"),
    }
    for name in (
        "AWS_PROFILE",
        "AWS_SESSION_TOKEN",
        "AWS_SECURITY_TOKEN",
        "AWS_WEB_IDENTITY_TOKEN_FILE",
        "AWS_ROLE_ARN",
    ):
        env.pop(name, None)
    owner = secrets.token_hex(16)
    container = None
    child = None
    failures = []
    record = {
        "kmsCommit": KMS_COMMIT,
        "localstackImage": LOCALSTACK,
        "status": "running",
    }
    print(f"Reporter KMS results: {run}", flush=True)

    def command(
        args, *, cwd=ROOT, timeout=120, capture=False, output=None, errors=None
    ):
        result = subprocess.run(
            args,
            cwd=cwd,
            env=env,
            check=True,
            timeout=timeout,
            stdout=subprocess.PIPE if capture else output,
            stderr=(
                subprocess.PIPE
                if capture
                else errors if errors is not None else subprocess.STDOUT
            ),
            text=True,
        )
        return result.stdout.strip() if capture else None

    launching = False
    pending_signal = None

    def interrupted(signum, _frame):
        nonlocal pending_signal
        if launching:
            pending_signal = signum
            return
        raise RuntimeError(f"interrupted by signal {signum}")

    handlers = {
        s: signal.signal(s, interrupted) for s in (signal.SIGINT, signal.SIGTERM)
    }
    try:
        container = command(
            [
                "docker",
                "run",
                "--detach",
                "--name",
                run.name,
                "--label",
                f"akt.reporter-kms.owner={owner}",
                "--cidfile",
                str(private / "container.id"),
                "--publish",
                "127.0.0.1::4566",
                "--env",
                "SERVICES=kms",
                "--health-cmd",
                "curl -fsS http://localhost:4566/_localstack/health",
                "--health-interval",
                "1s",
                "--health-timeout",
                "5s",
                "--health-retries",
                "60",
                LOCALSTACK,
            ],
            capture=True,
            timeout=300,
        )
        deadline = time.monotonic() + 90
        while True:
            info = json.loads(command(["docker", "inspect", container], capture=True))[
                0
            ]
            if info["State"].get("Health", {}).get("Status") == "healthy":
                break
            if not info["State"]["Running"] or time.monotonic() >= deadline:
                raise RuntimeError("LocalStack did not become healthy")
            time.sleep(0.5)
        ports = info["NetworkSettings"]["Ports"]["4566/tcp"]
        if len(ports) != 1 or ports[0]["HostIp"] != "127.0.0.1":
            raise RuntimeError("LocalStack must have one loopback-only port")
        endpoint = f"http://127.0.0.1:{int(ports[0]['HostPort'])}"

        source = private / "kms-src"
        source.mkdir()
        command(["git", "init", "-q", str(source)])
        command(
            [
                "git",
                "-C",
                str(source),
                "fetch",
                "-q",
                "--depth",
                "1",
                "https://github.com/cosmos/kms.git",
                KMS_COMMIT,
            ]
        )
        command(["git", "-C", str(source), "checkout", "-q", "FETCH_HEAD"])
        if (
            command(["git", "-C", str(source), "rev-parse", "HEAD"], capture=True)
            != KMS_COMMIT
        ):
            raise RuntimeError("Cosmos-KMS source pin differs")
        binary = private / "kms"
        with (run / "build.log").open("w") as log:
            command(
                ["go", "build", "-mod=readonly", "-o", str(binary), "./cmd/kms"],
                cwd=source,
                timeout=900,
                output=log,
            )

        key_id = command(
            [
                "aws",
                "--endpoint-url",
                endpoint,
                "kms",
                "create-key",
                "--key-spec",
                "ECC_SECG_P256K1",
                "--key-usage",
                "SIGN_VERIFY",
                "--query",
                "KeyMetadata.KeyId",
                "--output",
                "text",
            ],
            capture=True,
        )
        home = private / "home"
        home.mkdir(mode=0o700)
        with (run / "setup.log").open("w") as log:
            command(
                [
                    "openssl",
                    "req",
                    "-x509",
                    "-newkey",
                    "ec",
                    "-pkeyopt",
                    "ec_paramgen_curve:P-256",
                    "-nodes",
                    "-days",
                    "1",
                    "-subj",
                    "/CN=akt-reporter kms gate CA",
                    "-keyout",
                    "ca-key.pem",
                    "-out",
                    "ca.pem",
                    "-addext",
                    "basicConstraints=critical,CA:TRUE",
                    "-addext",
                    "keyUsage=critical,keyCertSign",
                    "-addext",
                    "subjectKeyIdentifier=hash",
                ],
                cwd=home,
                output=log,
            )
            command(
                [
                    "openssl",
                    "req",
                    "-newkey",
                    "ec",
                    "-pkeyopt",
                    "ec_paramgen_curve:P-256",
                    "-nodes",
                    "-subj",
                    "/CN=127.0.0.1",
                    "-keyout",
                    "server-key.pem",
                    "-out",
                    "server.csr",
                ],
                cwd=home,
                output=log,
            )
            (home / "server.ext").write_text(
                "authorityKeyIdentifier=keyid:always\nsubjectKeyIdentifier=hash\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=IP:127.0.0.1\n"
            )
            command(
                [
                    "openssl",
                    "x509",
                    "-req",
                    "-in",
                    "server.csr",
                    "-CA",
                    "ca.pem",
                    "-CAkey",
                    "ca-key.pem",
                    "-CAcreateserial",
                    "-days",
                    "1",
                    "-extfile",
                    "server.ext",
                    "-out",
                    "server.pem",
                ],
                cwd=home,
                output=log,
            )
        (home / "secp-eth.hex").write_text(
            command(["openssl", "rand", "-hex", "32"], capture=True) + "\n"
        )
        (home / "kms.yaml").write_text(
            f"""grpc:
  listen: 127.0.0.1:0
  tls_cert: server.pem
  tls_key: server-key.pem
  keys:
    - id: secp-eth
      backend: file
      algorithm: secp256k1eth
      key_file: secp-eth.hex
    - id: secp
      backend: awskms
      algorithm: secp256k1
      key_id: {key_id}
      region: us-east-1
      endpoint: {endpoint}
"""
        )
        for path in home.iterdir():
            path.chmod(0o600)
        with (run / "kms.log").open("w") as log:
            launching = True
            child = subprocess.Popen(
                [str(binary), "start", "--home", str(home)],
                cwd=ROOT,
                env=env,
                stdout=log,
                stderr=subprocess.STDOUT,
            )
            launching = False
            if pending_signal is not None:
                interrupted(pending_signal, None)
            trust = ssl.create_default_context(cafile=str(home / "ca.pem"))
            deadline = time.monotonic() + 60
            while True:
                if child.poll() is not None:
                    raise RuntimeError(
                        "Cosmos-KMS exited before readiness; see kms.log"
                    )
                # The pinned KMS logs listener.Addr() after binding the ephemeral port.
                match = re.search(
                    r"serving signerservice gRPC[^\n]*?127\.0\.0\.1:(\d+)\b",
                    (run / "kms.log").read_text(),
                )
                if match:
                    port = int(match[1])
                    with socket.create_connection(
                        ("127.0.0.1", port), timeout=2
                    ) as sock:
                        with trust.wrap_socket(sock, server_hostname="127.0.0.1"):
                            break
                if time.monotonic() >= deadline:
                    raise RuntimeError("Cosmos-KMS listener readiness timed out")
                time.sleep(0.2)
            env.update(
                {
                    "REPORTER_KMS_ADDR": f"127.0.0.1:{port}",
                    "REPORTER_KMS_CA": str(home / "ca.pem"),
                    "REPORTER_KMS_KEYS": "secp-eth:ECDSA_SECP256K1ETH,secp:ECDSA_SECP256K1",
                }
            )
            with (run / "tests.json").open("w") as results, (
                run / "test-build.log"
            ).open("w") as errors:
                command(
                    [
                        "go",
                        "test",
                        "-mod=readonly",
                        "-json",
                        "-tags=e2e.integration",
                        "./operator/reporter/signer/",
                        "-run",
                        "^TestRemoteAgainstKMS$",
                        "-count=1",
                        "-timeout=5m",
                    ],
                    timeout=600,
                    output=results,
                    errors=errors,
                )
            require_passes(run / "tests.json", EXPECTED)
            record["status"] = "passed"
    except Exception as error:
        failures.append(f"{type(error).__name__}: {error}")
    finally:
        for sig, handler in handlers.items():
            signal.signal(sig, signal.SIG_IGN)
        if child is not None:
            try:
                if child.poll() is None:
                    child.terminate()
                try:
                    child.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait(timeout=5)
            except Exception as error:
                failures.append(f"Cosmos-KMS cleanup: {error}")
        if container is None and (private / "container.id").exists():
            container = (private / "container.id").read_text().strip()
        if not container:
            try:
                container = command(
                    [
                        "docker",
                        "ps",
                        "-aq",
                        "--no-trunc",
                        "--filter",
                        f"name=^/{run.name}$",
                        "--filter",
                        f"label=akt.reporter-kms.owner={owner}",
                    ],
                    capture=True,
                )
            except Exception as error:
                failures.append(f"LocalStack lookup: {error}")
        if container:
            try:
                with (run / "localstack.log").open("w") as log:
                    command(["docker", "logs", container], output=log)
            except Exception as error:
                failures.append(f"LocalStack log collection: {error}")
            try:
                command(["docker", "rm", "--force", container], capture=True)
            except subprocess.CalledProcessError as error:
                # Keep the daemon's reason without publishing endpoint URLs or paths.
                detail = re.sub(
                    r"(?i)\b[a-z][a-z0-9+.-]*://[^\s]+|(?<!\w)/[^\s]+",
                    "[redacted endpoint]",
                    error.stderr.strip(),
                )
                failures.append(f"LocalStack removal: {error}: {detail}")
            except Exception as error:
                failures.append(f"LocalStack removal: {error}")
        if child is None or child.poll() is not None:
            shutil.rmtree(private)
        record["errors"] = failures
        if failures:
            record["status"] = "failed"
        (run / "result.json").write_text(json.dumps(record, indent=2) + "\n")
        for sig, handler in handlers.items():
            signal.signal(sig, handler)
    if failures:
        raise RuntimeError("; ".join(failures) + f"; evidence: {run}")
    print(
        "Cosmos-KMS: both schemes passed; owned service, container and private fixtures removed."
    )


if __name__ == "__main__":
    os.umask(0o077)
    try:
        main()
    except Exception as error:
        sys.exit(str(error))
