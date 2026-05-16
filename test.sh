set -e

TOKEN="password"
URL="http://localhost/webdav"

curl -i -u "webdav:${TOKEN}" -X OPTIONS "${URL}/"

{
  echo webdav
  sleep 1
  echo "${TOKEN}"
  sleep 1
  echo "rmcol cadaver-test"
  echo "mkcol cadaver-test"
  sleep 1
  echo "cd cadaver-test"
  sleep 1
  echo "put README.md README.md"
  sleep 1
  echo "ls"
  sleep 1
  echo "cat README.md"
  sleep 1
  echo "lock README.md"
  sleep 1
  echo "unlock README.md"
  sleep 1
  echo "copy README.md README-copy.md"
  sleep 1
  echo "move README.md README-moved.md"
  sleep 1
  echo "ls"
  sleep 1
  echo "delete README-moved.md"
  echo "delete README-copy.md"
  echo "cd .."
  echo "rmcol cadaver-test"
  sleep 1
  echo "quit"
} | cadaver "${URL}"
