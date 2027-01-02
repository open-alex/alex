#!/usr/bin/env bash
# 造一张自签证书和它的私钥，发布时给 Mac 程序签名用。用法见 docs/release.md 的「给 Mac 程序签名」。
#   new-signing.sh 目录     目录要在仓库外面，而且还不存在
# 不改默认钥匙串，也不加进搜索列表。证书里只有 Alex 这个名字。
set -euo pipefail
umask 077
dir=${1:?写上放证书和私钥的目录，要在仓库外面}
[[ ! -e $dir ]] || { echo "$dir 已经有了。换一张证书，每台 Mac 都要重新放行一次；确定要换，先把它移走" >&2; exit 1; }
mkdir -p "$(dirname "$dir")"
mkdir -m 700 "$dir"
dir=$(cd "$dir" && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
openssl=/usr/bin/openssl
$openssl rand -hex 32 | tr -d '\n' >"$dir/unlock"
cat >"$work/request" <<'C'
[req]
distinguished_name=name
x509_extensions=uses
prompt=no
[name]
CN=Alex Code Signing
[uses]
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=critical,codeSigning
subjectKeyIdentifier=hash
C
$openssl req -x509 -newkey rsa:3072 -sha256 -nodes -days 7300 -config "$work/request" -keyout "$work/key.pem" -out "$dir/alex-signing.cer.pem" 2>/dev/null
$openssl pkcs12 -export -inkey "$work/key.pem" -in "$dir/alex-signing.cer.pem" -name "Alex Code Signing" -out "$work/key.p12" -passout "file:$dir/unlock"
chain=$dir/alex-signing.keychain-db
password=$(cat "$dir/unlock")
# 密码走标准输入，不进进程列表。
security -i >/dev/null <<S
create-keychain -p $password "$chain"
set-keychain-settings "$chain"
unlock-keychain -p $password "$chain"
import "$work/key.p12" -k "$chain" -f pkcs12 -P $password -T /usr/bin/codesign
set-key-partition-list -S apple-tool:,apple: -s -k $password "$chain"
S
security find-identity -p codesigning "$chain" | grep -q "Alex Code Signing" || { echo "私钥没有放进 $chain" >&2; exit 1; }
echo "做好了：$dir。在登记文件里写上 \"signing\": \"$dir\"。"
