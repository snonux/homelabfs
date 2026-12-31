"""Build a single disposable FreeBSD package from a clean checkout."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
OUT = Path('bin/freebsd-amd64')
PKG = os.environ.get('HFS_PKG', '/usr/local/sbin/pkg')
TARGET = dict(os.environ, GOOS='freebsd', GOARCH='amd64', GOAMD64='v1',
              CGO_ENABLED='0', GOFLAGS='', GOWORK='off')


def output(*args):
    return subprocess.check_output(args, text=True, env=TARGET).strip()


def notices():
    """Include the Go license and the notices of the target daemon's module graph."""
    root = Path(output('go', 'env', 'GOROOT'))
    license_path = root / 'LICENSE'
    if not license_path.exists() and root == Path('/usr/lib/golang'):
        license_path = Path('/usr/share/licenses/golang/LICENSE')
    yield output('go', 'version'), license_path
    template = '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}'
    deps = output('go', 'list', '-mod=readonly', '-deps', '-f', template, './cmd/homelabfs')
    for line in sorted(set(deps.splitlines())):
        module, directory = line.split('\t')
        files = sorted(Path(directory).iterdir())
        if not any(f.name in ('LICENSE', 'LICENSE.txt') for f in files):
            raise SystemExit('Missing license for ' + module)
        for path in files:
            if path.name in ('LICENSE', 'LICENSE.txt', 'NOTICE', 'NOTICE.txt'):
                yield module, path


def stage(root, revision):
    prefix = root / 'usr/local'
    docs = prefix / 'share/doc/homelabfs'
    for directory in (docs, prefix / 'bin', prefix / 'etc/rc.d', prefix / 'libexec'):
        directory.mkdir(parents=True)
    shutil.copyfile('LICENSE', docs / 'LICENSE')
    for service in ('homelabfs', 'homelabfs_launch'):
        shutil.copyfile(HERE / service, prefix / 'etc/rc.d' / service)
    shutil.copyfile(HERE.parent / 'nfs-supervise/homelabfs_supervise', prefix / 'libexec/homelabfs_supervise')
    daemon = prefix / 'bin/homelabfs'
    subprocess.run(['go', 'build', '-mod=readonly', '-trimpath', '-buildvcs=true',
                    '-o', daemon, './cmd/homelabfs'], check=True, env=TARGET)
    info = output('go', 'version', '-m', daemon)
    if 'vcs.revision=' + revision not in info or 'vcs.modified=false' not in info:
        raise SystemExit('Unexpected or dirty daemon revision')
    (docs / 'BUILD').write_text('homelabfs' + info[info.index(':'):] + '\npkg ' + output(PKG, '-v') + '\n')
    with (docs / 'NOTICES').open('wb') as f:
        for module, path in notices():
            f.write(('\n' + module + ' ' + path.name + '\n').encode())
            f.write(path.read_bytes())


def create(tmp, revision, timestamp):
    manifest = json.loads((HERE / 'manifest.json').read_text())
    manifest['version'] += '.d' + timestamp + '.g' + revision[:12]
    manifest['annotations']['source_revision'] = revision
    root = tmp / 'root'
    stage(root, revision)
    files = {'/' + p.relative_to(root).as_posix(): p for p in root.rglob('*') if p.is_file()}
    if files.keys() != manifest['files'].keys():
        raise SystemExit('Manifest does not match the staged files')
    for name, path in files.items():
        path.chmod(int(manifest['files'][name]['perm'], 8))
    spec = tmp / '+MANIFEST'
    spec.write_text(json.dumps(manifest))
    subprocess.run([PKG, '-o', 'ABI=' + manifest['abi'], '-o', 'OSVERSION=1500000',
                    'create', '-f', 'tzst', '-t', timestamp, '-T', '1', '-M', spec,
                    '-r', root, '-o', tmp], check=True)
    return tmp / (manifest['name'] + '-' + manifest['version'] + '.pkg')


def main():
    if not Path(PKG).is_absolute() or not os.access(PKG, os.X_OK) or Path(PKG).resolve() == Path('/usr/sbin/pkg'):
        raise SystemExit('Set HFS_PKG to the absolute path of a built pkg, not the bootstrap program')
    if output('git', 'status', '--porcelain'):
        raise SystemExit('Build from a clean checkout')
    revision, timestamp = output('git', 'show', '-s', '--format=%H %ct', 'HEAD').split()
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=OUT) as directory:
        package = create(Path(directory).resolve(), revision, timestamp)
        digest = hashlib.sha256(package.read_bytes()).hexdigest()
        destination = OUT / package.name
        os.link(package, destination)  # never replace an earlier candidate
        print(digest, destination)


if __name__ == '__main__':
    main()
