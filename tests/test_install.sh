#!/bin/sh
set -eu

REPO_DIR=$(CDPATH='' cd "${0%/*}/.." && pwd)
WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/herdr-install-test.XXXXXX")
trap 'status=$?; rm -rf "$WORK_DIR"; exit $status' EXIT INT TERM

# Load the installer functions without executing main.
sed '$d' "$REPO_DIR/install.sh" > "$WORK_DIR/install-functions.sh"
# shellcheck source=/dev/null
. "$WORK_DIR/install-functions.sh"

release_json='{
  "assets": [{
    "url": "https://api.github.com/repos/0cv/herdr-mobile-relay/releases/assets/123",
    "name": "herdr-mobile-relay_0.9.0_linux_amd64.tar.gz",
    "uploader": {
      "url": "https://api.github.com/users/0cv"
    }
  }, {
    "url": "https://api.github.com/repos/0cv/herdr-mobile-relay/releases/assets/124",
    "name": "checksums.txt",
    "uploader": {
      "url": "https://api.github.com/users/0cv"
    }
  }]
}'

archive_url=$(resolve_asset_url "$release_json" "herdr-mobile-relay_0.9.0_linux_amd64.tar.gz")
checksum_url=$(resolve_asset_url "$release_json" "checksums.txt")
test "$archive_url" = "https://api.github.com/repos/0cv/herdr-mobile-relay/releases/assets/123"
test "$checksum_url" = "https://api.github.com/repos/0cv/herdr-mobile-relay/releases/assets/124"

commit_json='{"sha":"0123456789abcdef0123456789abcdef01234567","commit":{"tree":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}'
test "$(resolve_tag_revision "$commit_json")" = "0123456789abcdef0123456789abcdef01234567"

# git ls-remote output: an annotated tag's peeled ^{} line names the commit; a
# lightweight tag has only its own line; another tag never matches.
annotated='1111111111111111111111111111111111111111	refs/tags/v1.2.3
2222222222222222222222222222222222222222	refs/tags/v1.2.3^{}'
test "$(resolve_ls_remote_revision "$annotated" v1.2.3)" = "2222222222222222222222222222222222222222"
test "$(resolve_ls_remote_revision "3333333333333333333333333333333333333333	refs/tags/v1.2.3" v1.2.3)" = "3333333333333333333333333333333333333333"
test -z "$(resolve_ls_remote_revision "4444444444444444444444444444444444444444	refs/tags/v1.2.30" v1.2.3)"

sentinel_root="$WORK_DIR/custom-root"
write_install_sentinel "$sentinel_root"
canonical_root=$(CDPATH='' cd "$sentinel_root" && pwd -P)
grep -Fx 'product=herdr-mobile-relay' "$sentinel_root/.herdr-mobile-relay-installation" >/dev/null
grep -Fx "root=$canonical_root" "$sentinel_root/.herdr-mobile-relay-installation" >/dev/null

sentinel_target="$WORK_DIR/sentinel-target"
mv "$sentinel_root/.herdr-mobile-relay-installation" "$sentinel_target"
ln -s "$sentinel_target" "$sentinel_root/.herdr-mobile-relay-installation"
if (write_install_sentinel "$sentinel_root") 2>/dev/null; then
    echo "write_install_sentinel accepted a symlinked ownership sentinel" >&2
    exit 1
fi
rm "$sentinel_root/.herdr-mobile-relay-installation"
mv "$sentinel_target" "$sentinel_root/.herdr-mobile-relay-installation"

chmod 644 "$sentinel_root/.herdr-mobile-relay-installation"
if (write_install_sentinel "$sentinel_root") 2>/dev/null; then
    echo "write_install_sentinel accepted a public ownership sentinel" >&2
    exit 1
fi
chmod 600 "$sentinel_root/.herdr-mobile-relay-installation"
ln "$sentinel_root/.herdr-mobile-relay-installation" "$WORK_DIR/hard-linked-sentinel"
if (write_install_sentinel "$sentinel_root") 2>/dev/null; then
    echo "write_install_sentinel accepted a hard-linked ownership sentinel" >&2
    exit 1
fi
rm "$WORK_DIR/hard-linked-sentinel"
write_install_sentinel "$sentinel_root"

unowned_root="$WORK_DIR/unowned"
mkdir -p "$unowned_root"
printf 'personal data\n' > "$unowned_root/keep.txt"
if (write_install_sentinel "$unowned_root") 2>/dev/null; then
    echo "write_install_sentinel claimed a nonempty unowned directory" >&2
    exit 1
fi
[ -f "$unowned_root/keep.txt" ]
[ ! -e "$unowned_root/.herdr-mobile-relay-installation" ]

legacy_home="$WORK_DIR/legacy-home"
legacy_release="$legacy_home/.local/share/herdr-mobile-relay"
legacy_config="$legacy_home/.config/herdr-mobile-relay"
legacy_cache="$legacy_home/.cache/herdr-mobile-relay"
mkdir -p "$legacy_config/device-auth" "$legacy_config/push" "$legacy_cache/claude-history" "$legacy_cache/uploads"
printf "HERDR_RELAY_TOKEN='legacy-token'\nHERDR_RELAY_INSTANCE_ID='legacy-instance'\n" > "$legacy_config/relay.env"
printf 'https://app.example.test\n' > "$legacy_config/phone-app-origin-configured"
printf '{"schema_version":1,"credentials":[]}\n' > "$legacy_config/device-auth/devices.json"
printf '[]\n' > "$legacy_config/push/subscriptions.json"
printf '{"state":"failed"}\n' > "$legacy_config/update-state.json"
printf '{"state":"idle"}\n' > "$legacy_config/app-deploy-state.json"
printf 'private-token\n' > "$legacy_config/github-token"
chmod 600 "$legacy_config/github-token"
printf '{"id":"legacy"}\n' > "$legacy_cache/activity.jsonl"
printf '[]\n' > "$legacy_cache/activity.tombstones"
mkdir -p "$legacy_cache/push"
printf 'private-key\n' > "$legacy_cache/push/vapid_private.pem"
printf 'verified\n' > "$legacy_cache/approval-verification-1"
printf '{"history":["preserved"]}\n' > "$legacy_cache/claude-history/pane.json"
HOME="$legacy_home"
prepare_install_roots "$legacy_release" "$legacy_config" "$legacy_cache"
test -f "$legacy_config/.herdr-mobile-relay-installation"
test -f "$legacy_cache/.herdr-mobile-relay-installation"
grep -F legacy-token "$legacy_config/relay.env" >/dev/null
test "$(cat "$legacy_config/phone-app-origin-configured")" = "https://app.example.test"
test "$(cat "$legacy_config/device-auth/devices.json")" = '{"schema_version":1,"credentials":[]}'
grep -F failed "$legacy_config/update-state.json" >/dev/null
grep -F idle "$legacy_config/app-deploy-state.json" >/dev/null
grep -F preserved "$legacy_cache/claude-history/pane.json" >/dev/null

symlink_config="$WORK_DIR/symlink-config"
mkdir -p "$symlink_config"
printf "HERDR_RELAY_TOKEN='legacy-token'\n" > "$symlink_config/relay.env"
ln -s "$legacy_config/relay.env" "$symlink_config/linked.env"
if (write_install_sentinel "$symlink_config" config) 2>/dev/null; then
    echo "write_install_sentinel accepted a symlinked legacy config" >&2
    exit 1
fi
test ! -e "$symlink_config/.herdr-mobile-relay-installation"

xdg_home="$WORK_DIR/xdg-home"
xdg_release="$xdg_home/.local/share/herdr-mobile-relay"
xdg_config="$xdg_home/.config/herdr-mobile-relay"
old_cache="$xdg_home/.cache/herdr-mobile-relay"
new_cache="$xdg_home/custom-cache/herdr-mobile-relay"
mkdir -p "$xdg_config/push" "$old_cache/claude-history"
printf "HERDR_RELAY_TOKEN='xdg-token'\n" > "$xdg_config/relay.env"
printf '[]\n' > "$xdg_config/push/subscriptions.json"
printf '{"history":["migrated"]}\n' > "$old_cache/claude-history/pane.json"
mkdir -p "$new_cache"
printf '#!/bin/sh\n' > "$new_cache/post-install.sh"
printf 'legacy waiter\n' > "$new_cache/post-install.log"
HOME="$xdg_home"
prepare_install_roots "$xdg_release" "$xdg_config" "$new_cache"
test ! -e "$old_cache"
grep -F migrated "$new_cache/claude-history/pane.json" >/dev/null
grep -F 'legacy waiter' "$new_cache/post-install.log" >/dev/null
test -f "$new_cache/.herdr-mobile-relay-installation"

timeout_started=$(date +%s)
if run_with_timeout 1 sleep 3; then
    echo "run_with_timeout did not time out" >&2
    exit 1
fi
timeout_finished=$(date +%s)
test "$((timeout_finished - timeout_started))" -lt 3

signal_downloader="$WORK_DIR/signal-downloader"
for signal_kind in wget curl; do
    signal_bin="$WORK_DIR/signal-bin-$signal_kind"
    mkdir -p "$signal_bin"
    for signal_command in awk dirname find head mktemp rm sed sleep tar tr uname; do
        ln -s "$(command -v "$signal_command")" "$signal_bin/$signal_command"
    done
    ln -s "$signal_downloader" "$signal_bin/$signal_kind"
done
cat > "$signal_downloader" <<'EOF'
#!/bin/sh
output=-
url=
case "${0##*/}" in
    wget)
        for arg do
            case "$arg" in
                --output-document=*) output=${arg#--output-document=} ;;
                *) url=$arg ;;
            esac
        done
        ;;
    curl)
        expect_output=0
        for arg do
            if [ "$expect_output" -eq 1 ]; then
                output=$arg
                expect_output=0
                continue
            fi
            case "$arg" in
                --output) expect_output=1 ;;
                --output=*) output=${arg#--output=} ;;
                *) url=$arg ;;
            esac
        done
        ;;
    *)
        exit 1
        ;;
esac
hang() {
    printf '%s\n' "$$" > "$DOWNLOAD_PID_FILE"
    trap 'exit 143' INT TERM
    while :; do
        sleep 1
    done
}
case "$url" in
    *commits/*)
        if [ "$DOWNLOAD_HANG_STAGE" = commits ]; then
            hang
        fi
        data='{"sha":"0123456789abcdef0123456789abcdef01234567"}'
        ;;
    *checksums.txt)
        data='placeholder'
        ;;
    *tar.gz)
        if [ "$DOWNLOAD_HANG_STAGE" = archive ]; then
            hang
        fi
        data=placeholder
        ;;
    *)
        exit 1
        ;;
esac
if [ "$output" = "-" ]; then
    printf '%s' "$data"
else
    printf '%s\n' "$data" > "$output"
fi
EOF
chmod 700 "$signal_downloader"

run_signal_install() {
    signal_kind=$1
    signal_stage=$2
    signal_root="$WORK_DIR/signal-$signal_kind-$signal_stage"
    signal_bin="$WORK_DIR/signal-bin-$signal_kind"
    signal_tmp="$signal_root/tmp"
    signal_home="$signal_root/home"
    signal_pid_file="$signal_root/downloader.pid"
    signal_log="$signal_root/install.log"
    mkdir -p "$signal_tmp" "$signal_home"
    (
        PATH="$signal_bin" \
        HOME="$signal_home" \
        TMPDIR="$signal_tmp" \
        VERSION=1.2.3 \
        DOWNLOAD_HANG_STAGE="$signal_stage" \
        DOWNLOAD_PID_FILE="$signal_pid_file" \
        /bin/sh "$REPO_DIR/install.sh" >"$signal_log" 2>&1
    ) &
    signal_installer_pid=$!
    signal_wait=0
    while [ ! -s "$signal_pid_file" ] && [ "$signal_wait" -lt 10 ]; do
        sleep 1
        signal_wait=$((signal_wait + 1))
    done
    if [ ! -s "$signal_pid_file" ]; then
        cat "$signal_log" >&2 || true
        kill "$signal_installer_pid" 2>/dev/null || true
        wait "$signal_installer_pid" 2>/dev/null || true
        echo "installer signal test did not reach $signal_kind $signal_stage download" >&2
        return 1
    fi
    signal_downloader_pid=$(cat "$signal_pid_file")
    kill -TERM "$signal_installer_pid"
    if wait "$signal_installer_pid"; then
        signal_status=0
    else
        signal_status=$?
    fi
    if [ "$signal_status" -ne 143 ]; then
        cat "$signal_log" >&2 || true
        echo "installer did not exit with SIGTERM status: $signal_status" >&2
        return 1
    fi
    if kill -0 "$signal_downloader_pid" 2>/dev/null; then
        kill -KILL "$signal_downloader_pid" 2>/dev/null || true
        echo "installer left the $signal_kind downloader running" >&2
        return 1
    fi
    test -z "$(find "$signal_tmp" -mindepth 1 -maxdepth 1 -print -quit)"
}

# With Git present, the tag resolves through Git and the API is never asked.
# Without Git, an API refused for its hourly limit is reported as that limit.
api_bin="$WORK_DIR/api-bin"
mkdir -p "$api_bin"
for api_command in awk date dirname find head mktemp rm sed sleep tar tr uname; do
    ln -s "$(command -v "$api_command")" "$api_bin/$api_command"
done
cat > "$api_bin/curl" <<'EOF'
#!/bin/sh
output=-
url=
expect_output=0
for arg do
    if [ "$expect_output" -eq 1 ]; then output=$arg; expect_output=0; continue; fi
    case "$arg" in
        --output) expect_output=1 ;;
        *) url=$arg ;;
    esac
done
printf '%s\n' "$url" >> "$API_URL_LOG"
case "$url" in
    *api.github.com/rate_limit) data='{"resources":{"core":{"limit":60,"remaining":0,"reset":1800000000,"used":60}}}' ;;
    *api.github.com/*) exit 22 ;;
    *checksums.txt) data=placeholder ;;
    *tar.gz) data=placeholder ;;
    *) exit 1 ;;
esac
if [ "$output" = "-" ]; then printf '%s' "$data"; else printf '%s\n' "$data" > "$output"; fi
EOF
chmod 700 "$api_bin/curl"
git_bin="$WORK_DIR/git-bin"
mkdir -p "$git_bin"
cat > "$git_bin/git" <<'EOF'
#!/bin/sh
printf '%s\n' "git $*" >> "$API_URL_LOG"
printf '1111111111111111111111111111111111111111\trefs/tags/v1.2.3\n2222222222222222222222222222222222222222\trefs/tags/v1.2.3^{}\n'
EOF
chmod 700 "$git_bin/git"

run_api_install() {
    api_root="$WORK_DIR/api-$1"
    mkdir -p "$api_root/home" "$api_root/tmp"
    : > "$api_root/urls"
    PATH="$2" HOME="$api_root/home" TMPDIR="$api_root/tmp" VERSION="${3:-1.2.3}" API_URL_LOG="$api_root/urls" \
        /bin/sh "$REPO_DIR/install.sh" > "$api_root/install.log" 2>&1 || true
}

run_api_install with-git "$git_bin:$api_bin"
grep -q 'ls-remote https://github.com/0cv/herdr-mobile-relay.git refs/tags/v1.2.3' "$WORK_DIR/api-with-git/urls"
! grep -q 'api.github.com' "$WORK_DIR/api-with-git/urls"
grep -q 'checksums.txt must contain one exact entry' "$WORK_DIR/api-with-git/install.log"

run_api_install no-git "$api_bin"
grep -q 'api.github.com/repos/0cv/herdr-mobile-relay/commits/v1.2.3' "$WORK_DIR/api-no-git/urls"
grep -q "GitHub's limit of 60 requests an hour from this network is used up. Try again after [0-9][0-9]:[0-9][0-9] UTC, or sign in with GitHub CLI" "$WORK_DIR/api-no-git/install.log"
! grep -q 'private repositories require' "$WORK_DIR/api-no-git/install.log"

# A release candidate is installed by its own tag, like a release.
run_api_install rc "$git_bin:$api_bin" 1.2.3-rc.4
grep -q 'ls-remote https://github.com/0cv/herdr-mobile-relay.git refs/tags/v1.2.3-rc.4' "$WORK_DIR/api-rc/urls"
! grep -q 'VERSION must use' "$WORK_DIR/api-rc/install.log"
run_api_install rc-with-v "$git_bin:$api_bin" v1.2.3-rc.12
grep -q 'refs/tags/v1.2.3-rc.12' "$WORK_DIR/api-rc-with-v/urls"
# Anything else is refused before anything is downloaded.
for bad in 1.2 1.2.3.4 1.2.3-rc 1.2.3-rc. 1.2.3-rc.0 1.2.3-rc.01 1.2.3-rc.a 1.2.3-beta.1 1.2.3-rc.1-rc.2 -rc.1 latest; do
    run_api_install bad "$git_bin:$api_bin" "$bad"
    grep -q 'VERSION must use MAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH-rc.N' "$WORK_DIR/api-bad/install.log" || {
        echo "installer accepted VERSION=$bad" >&2
        exit 1
    }
    [ ! -s "$WORK_DIR/api-bad/urls" ] || { echo "installer reached the network for VERSION=$bad" >&2; exit 1; }
done

run_signal_install wget commits
run_signal_install wget archive
run_signal_install curl commits
run_signal_install curl archive

echo "install shell tests passed"
