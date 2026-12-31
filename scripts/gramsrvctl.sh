#!/usr/bin/env bash
# gramsrvctl: small operator CLI for a systemd-hosted gramsrv install.
#
# It wraps systemctl/journalctl and the existing /opt/gramsrv/bin/*.pre-*
# backup convention used by manual deploys, and adds a readiness wait so a
# restart/deploy either reaches active + listening or reports failure.
set -euo pipefail

GRAMSRV_DIR="${GRAMSRV_DIR:-/opt/gramsrv}"
GRAMSRV_BIN_DIR="${GRAMSRV_BIN_DIR:-$GRAMSRV_DIR/bin}"
GRAMSRV_ENV_FILE="${GRAMSRV_ENV_FILE:-$GRAMSRV_DIR/.env}"
GRAMSRV_SERVER_UNIT="${GRAMSRV_SERVER_UNIT:-gramsrv.service}"
GRAMSRV_ADMIN_UNIT="${GRAMSRV_ADMIN_UNIT:-gramsrv-admin.service}"
GRAMSRV_READY_TIMEOUT="${GRAMSRV_READY_TIMEOUT:-45}"

usage() {
	cat <<'EOF'
Usage: gramsrvctl <command> [options]

Commands:
  status                         systemd state, memory, ports and last ready line
  logs [options]                 show server logs (journalctl wrapper)
      -f, --follow               follow new log lines
      -n, --lines N              number of lines (default 200)
      --since TIME               journalctl --since value (e.g. "1 hour ago")
      --level LEVEL              debug | info | warn | error (and above)
      --grep PATTERN             filter output with grep -E
      --unit server|admin        which unit (default server)
  errors [--unit server|admin]   warning+ lines since boot, deduplicated
  restart [server|admin|all]     restart and wait for active + listening
  health                         check units, listening ports, Postgres/Redis
  deploy <binary> [--admin] [--no-restart]
                                 backup, atomically replace, restart, verify,
                                 auto-rollback on failure
  rollback [--admin]             restore the newest .pre-* backup and restart
  backup [args...]               run scripts/backup.sh from the install dir
  version                        print this script version

Environment overrides:
  GRAMSRV_DIR, GRAMSRV_BIN_DIR, GRAMSRV_ENV_FILE, GRAMSRV_SERVER_UNIT,
  GRAMSRV_ADMIN_UNIT, GRAMSRV_MT_PORT, GRAMSRV_ADMIN_API_PORT,
  GRAMSRV_ADMIN_UI_PORT, GRAMSRV_PUBLIC_PORT, GRAMSRV_POSTGRES_PORT,
  GRAMSRV_REDIS_PORT, GRAMSRV_READY_TIMEOUT

Ports and optional listeners are derived from $GRAMSRV_DIR/.env
(TELESRV_LISTEN, TELESRV_ADMIN_API_ADDR, TELESRV_ADMIN_UI_ADDR,
TELESRV_PUBLIC_LINK_WEB_ADDR, TELESRV_POSTGRES_DSN/-HOST_PORT,
TELESRV_REDIS_ADDR/-HOST_PORT); the GRAMSRV_* variables above win.
Admin API and public web checks are skipped when their addr is empty.
EOF
}

die() {
	echo "gramsrvctl: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

unit_for() {
	case "${1:-server}" in
	server) printf '%s\n' "$GRAMSRV_SERVER_UNIT" ;;
	admin) printf '%s\n' "$GRAMSRV_ADMIN_UNIT" ;;
	*) die "unknown unit '$1' (want server or admin)" ;;
	esac
}

bin_for() {
	case "${1:-server}" in
	server) printf '%s\n' "$GRAMSRV_BIN_DIR/gramsrv" ;;
	admin) printf '%s\n' "$GRAMSRV_BIN_DIR/gramsrv-admin" ;;
	*) die "unknown unit '$1' (want server or admin)" ;;
	esac
}

read_env_file_value() {
	local key="$1" file="$GRAMSRV_ENV_FILE" line value
	[ -r "$file" ] || return 1
	while IFS= read -r line || [ -n "$line" ]; do
		line="${line%$'\r'}"
		if [[ "$line" =~ ^[[:space:]]*(export[[:space:]]+)?([A-Za-z_][A-Za-z0-9_]*)[[:space:]]*=(.*)$ ]] && [ "${BASH_REMATCH[2]}" = "$key" ]; then
			value="${BASH_REMATCH[3]}"
			value="${value#"${value%%[![:space:]]*}"}"
			value="${value%"${value##*[![:space:]]}"}"
			if [[ "$value" =~ ^\"(.*)\"$ ]]; then
				value="${BASH_REMATCH[1]}"
			elif [[ "$value" =~ ^\'(.*)\'$ ]]; then
				value="${BASH_REMATCH[1]}"
			fi
			printf '%s\n' "$value"
			return 0
		fi
	done <"$file"
	return 1
}

resolve_cfg() {
	local key="$1" default="${2:-}" value
	if [[ -v "$key" ]]; then
		printf '%s\n' "${!key}"
		return 0
	fi
	if value="$(read_env_file_value "$key")"; then
		printf '%s\n' "$value"
		return 0
	fi
	printf '%s\n' "$default"
}

addr_host() {
	local addr="$1" host
	if [[ "$addr" == *:* ]]; then
		host="${addr%:*}"
	else
		host="$addr"
	fi
	host="${host#[}"
	host="${host%]}"
	case "$host" in
	"" | 0.0.0.0 | :: | "*") host=127.0.0.1 ;;
	esac
	printf '%s\n' "$host"
}

addr_port() {
	local addr="$1" default="$2" port
	port="${addr##*:}"
	if [[ "$port" =~ ^[0-9]+$ ]] && [ "$port" != "$addr" ]; then
		printf '%s\n' "$port"
	else
		printf '%s\n' "$default"
	fi
}

dsn_authority() {
	local dsn="$1" rest authority
	if [[ "$dsn" == *"://"* ]]; then
		rest="${dsn#*://}"
		authority="${rest%%[/?#]*}"
		authority="${authority##*@}"
		[ -n "$authority" ] || return 1
		printf '%s\n' "$authority"
		return 0
	fi
	return 1
}

dsn_query_value() {
	local dsn="$1" key="$2" value
	if [[ "$dsn" =~ [?\&]${key}=([^&[:space:]]+) ]]; then
		value="${BASH_REMATCH[1]}"
		value="${value//%2F//}"
		value="${value//%2f//}"
		printf '%s\n' "$value"
		return 0
	fi
	return 1
}

dsn_host() {
	local dsn="$1" authority host
	if authority="$(dsn_authority "$dsn")"; then
		if [[ "$authority" == \[* ]]; then
			host="${authority#[}"
			host="${host%%]*}"
		elif [[ "$authority" == *:* ]]; then
			host="${authority%:*}"
		else
			host="$authority"
		fi
		case "$host" in
		"" | 0.0.0.0 | ::) host=127.0.0.1 ;;
		esac
		printf '%s\n' "$host"
		return 0
	fi
	if host="$(dsn_query_value "$dsn" host)"; then
		printf '%s\n' "$host"
		return 0
	fi
	if [[ "$dsn" =~ host=([^&[:space:]]+) ]]; then
		printf '%s\n' "${BASH_REMATCH[1]}"
		return 0
	fi
	printf '%s\n' 127.0.0.1
}

dsn_port() {
	local dsn="$1" default="$2" authority port
	if port="$(dsn_query_value "$dsn" port)"; then
		if [[ "$port" =~ ^[0-9]+$ ]]; then
			printf '%s\n' "$port"
			return 0
		fi
	fi
	if authority="$(dsn_authority "$dsn")"; then
		if [[ "$authority" == \[* ]]; then
			if [[ "$authority" =~ ^\[[^]]*\]:([0-9]+)$ ]]; then
				printf '%s\n' "${BASH_REMATCH[1]}"
				return 0
			fi
		elif [[ "$authority" == *:* ]]; then
			port="${authority##*:}"
			if [[ "$port" =~ ^[0-9]+$ ]]; then
				printf '%s\n' "$port"
				return 0
			fi
		fi
		printf '%s\n' "$default"
		return 0
	fi
	if [[ "$dsn" =~ port=([0-9]+) ]]; then
		printf '%s\n' "${BASH_REMATCH[1]}"
		return 0
	fi
	printf '%s\n' "$default"
}

init_endpoints() {
	local listen admin_api admin_ui public_web pg_dsn redis_addr hostport

	listen="$(resolve_cfg TELESRV_LISTEN "0.0.0.0:2398")"
	GRAMSRV_MT_HOST="$(addr_host "$listen")"
	GRAMSRV_MT_PORT="${GRAMSRV_MT_PORT:-$(addr_port "$listen" 2398)}"

	admin_ui="$(resolve_cfg TELESRV_ADMIN_UI_ADDR "127.0.0.1:2600")"
	GRAMSRV_ADMIN_UI_HOST="$(addr_host "$admin_ui")"
	GRAMSRV_ADMIN_UI_PORT="${GRAMSRV_ADMIN_UI_PORT:-$(addr_port "$admin_ui" 2600)}"

	admin_api="$(resolve_cfg TELESRV_ADMIN_API_ADDR "")"
	if [ -n "${GRAMSRV_ADMIN_API_PORT:-}" ]; then
		GRAMSRV_ADMIN_API_HOST="$(addr_host "$admin_api")"
	elif [ -n "$admin_api" ]; then
		GRAMSRV_ADMIN_API_HOST="$(addr_host "$admin_api")"
		GRAMSRV_ADMIN_API_PORT="$(addr_port "$admin_api" 2599)"
	else
		GRAMSRV_ADMIN_API_HOST=""
		GRAMSRV_ADMIN_API_PORT=""
	fi

	public_web="$(resolve_cfg TELESRV_PUBLIC_LINK_WEB_ADDR "")"
	if [ -n "${GRAMSRV_PUBLIC_PORT:-}" ]; then
		GRAMSRV_PUBLIC_HOST="$(addr_host "$public_web")"
	elif [ -n "$public_web" ]; then
		GRAMSRV_PUBLIC_HOST="$(addr_host "$public_web")"
		GRAMSRV_PUBLIC_PORT="$(addr_port "$public_web" 2401)"
	else
		GRAMSRV_PUBLIC_HOST=""
		GRAMSRV_PUBLIC_PORT=""
	fi

	pg_dsn="$(resolve_cfg TELESRV_POSTGRES_DSN "")"
	hostport="$(resolve_cfg TELESRV_POSTGRES_HOST_PORT "")"
	if [ -n "${GRAMSRV_POSTGRES_PORT:-}" ]; then
		if [ -n "$pg_dsn" ]; then
			GRAMSRV_POSTGRES_HOST="$(dsn_host "$pg_dsn")"
		else
			GRAMSRV_POSTGRES_HOST="127.0.0.1"
		fi
	elif [ -n "$pg_dsn" ]; then
		GRAMSRV_POSTGRES_HOST="$(dsn_host "$pg_dsn")"
		GRAMSRV_POSTGRES_PORT="$(dsn_port "$pg_dsn" 5432)"
	elif [ -n "$hostport" ]; then
		GRAMSRV_POSTGRES_HOST="127.0.0.1"
		GRAMSRV_POSTGRES_PORT="$hostport"
	else
		GRAMSRV_POSTGRES_HOST="127.0.0.1"
		GRAMSRV_POSTGRES_PORT="5432"
	fi

	redis_addr="$(resolve_cfg TELESRV_REDIS_ADDR "")"
	hostport="$(resolve_cfg TELESRV_REDIS_HOST_PORT "")"
	if [ -n "${GRAMSRV_REDIS_PORT:-}" ]; then
		if [ -n "$redis_addr" ]; then
			GRAMSRV_REDIS_HOST="$(addr_host "$redis_addr")"
		else
			GRAMSRV_REDIS_HOST="127.0.0.1"
		fi
	elif [ -n "$redis_addr" ]; then
		GRAMSRV_REDIS_HOST="$(addr_host "$redis_addr")"
		GRAMSRV_REDIS_PORT="$(addr_port "$redis_addr" 6399)"
	elif [ -n "$hostport" ]; then
		GRAMSRV_REDIS_HOST="127.0.0.1"
		GRAMSRV_REDIS_PORT="$hostport"
	else
		GRAMSRV_REDIS_HOST="127.0.0.1"
		GRAMSRV_REDIS_PORT="6399"
	fi
}

endpoint_for() {
	case "${1:-server}" in
	server) printf '%s %s\n' "$GRAMSRV_MT_HOST" "$GRAMSRV_MT_PORT" ;;
	admin) printf '%s %s\n' "$GRAMSRV_ADMIN_UI_HOST" "$GRAMSRV_ADMIN_UI_PORT" ;;
	*) die "unknown unit '$1' (want server or admin)" ;;
	esac
}

tcp_target() {
	local host="$1"
	if [[ "$host" == *:* ]]; then
		printf '[%s]\n' "$host"
	else
		printf '%s\n' "$host"
	fi
}

is_tcp_open() {
	local host="$1" port="$2" target
	target="$(tcp_target "$host")"
	if command -v timeout >/dev/null 2>&1; then
		timeout 2 bash -c "exec 3<>/dev/tcp/$target/$port" 2>/dev/null
	else
		(exec 3<>"/dev/tcp/$target/$port") 2>/dev/null
	fi
}

# Wait until the systemd unit is active and its listener accepts connections.
# This is independent of TELESRV_LOG_LEVEL (the old implementation grepped an
# INFO line, so warn/error deployments always timed out). For Type=notify
# units active means READY=1 was already received.
wait_ready() {
	local target="$1"
	local unit host port state deadline
	unit="$(unit_for "$target")"
	read -r host port <<<"$(endpoint_for "$target")"
	deadline=$((SECONDS + GRAMSRV_READY_TIMEOUT))
	state=""
	while [ "$SECONDS" -lt "$deadline" ]; do
		state="$(systemctl show -p ActiveState --value "$unit" 2>/dev/null || true)"
		case "$state" in
		failed | inactive | deactivating)
			echo "$target unit entered state '$state' after restart" >&2
			return 1
			;;
		active | reloading)
			if is_tcp_open "$host" "$port"; then
				echo "$target ready ($host:$port, $state)"
				return 0
			fi
			;;
		esac
		sleep 0.5
	done
	echo "$target not ready: unit state '${state:-unknown}', $host:$port did not accept connections within ${GRAMSRV_READY_TIMEOUT}s" >&2
	return 1
}

priority_for() {
	case "${1,,}" in
	debug) echo 7 ;;
	info) echo 6 ;;
	notice) echo 5 ;;
	warn|warning) echo 4 ;;
	err|error) echo 3 ;;
	crit|critical) echo 2 ;;
	alert) echo 1 ;;
	emerg|emergency) echo 0 ;;
	*) die "unknown log level '$1'" ;;
	esac
}

strip_duplicate_timestamp() {
	# The default console format already has its own RFC3339 timestamp; journald
	# adds a second one. Remove only the internal one so JSON bodies stay intact.
	sed -E 's/(gramsrv(-admin)?\[[0-9]+\]: )20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9:.]+(Z|[+-][0-9]{4})[[:space:]]+/\1/'
}

level_rank() {
	case "${1,,}" in
	debug) echo 0 ;;
	info | notice) echo 1 ;;
	warn | warning) echo 2 ;;
	err | error) echo 3 ;;
	crit | critical) echo 4 ;;
	alert | emerg | emergency | fatal | panic) echo 5 ;;
	*) die "unknown log level '$1'" ;;
	esac
}

# Determine the effective logger format. EnvironmentFile values override the
# unit's Environment= default, so check process environment then .env, then the
# unit environment exposed by systemctl.
effective_log_format() {
	local unit="$1" value unit_env
	if [[ -v TELESRV_LOG_FORMAT ]]; then
		printf '%s\n' "${TELESRV_LOG_FORMAT,,}"
		return 0
	fi
	if value="$(read_env_file_value TELESRV_LOG_FORMAT)"; then
		printf '%s\n' "${value,,}"
		return 0
	fi
	if command -v systemctl >/dev/null 2>&1; then
		unit_env="$(systemctl show -p Environment --value "$unit" 2>/dev/null || true)"
		if [[ "$unit_env" =~ (^|[[:space:]])TELESRV_LOG_FORMAT=([^[:space:]]+) ]]; then
			value="${BASH_REMATCH[2]}"
			printf '%s\n' "${value,,}"
			return 0
		fi
	fi
	printf 'console\n'
}

filter_by_level() {
	local min_rank="$1"
	awk -v min="$min_rank" '
	function rank(name,   l) {
		l = tolower(name)
		if (l == "debug") return 0
		if (l == "info" || l == "notice") return 1
		if (l == "warn" || l == "warning") return 2
		if (l == "error") return 3
		if (l == "dpanic") return 4
		if (l == "panic" || l == "fatal") return 5
		return -1
	}
	{
		level = ""
		if (match($0, /"level":"[a-z]+"/)) {
			level = substr($0, RSTART + 9, RLENGTH - 10)
		} else if (match($0, /(DEBUG|INFO|WARN|ERROR|DPANIC|PANIC|FATAL)/)) {
			level = tolower(substr($0, RSTART, RLENGTH))
		}
		if (level != "" && rank(level) >= min) {
			print
			fflush()
		}
	}'
}

filter_pipeline() {
	local min_rank="${1:-}"
	if [ -n "$min_rank" ]; then
		filter_by_level "$min_rank"
	else
		cat
	fi
}

dedup_error_lines() {
	awk '
	{
		line = $0
		key = line
		sub(/^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[^ ]+ [^ ]+ /, "", key)
		sub(/\[[0-9]+\]/, "", key)
		if (key in idx) {
			counts[key]++
			next
		}
		idx[key] = ++n
		keys[n] = key
		lines[n] = line
		counts[key] = 1
	}
	END {
		for (i = 1; i <= n; i++) {
			k = keys[i]
			if (counts[k] > 1) {
				printf "%s  (x%d)\n", lines[i], counts[k]
			} else {
				print lines[i]
			}
		}
	}'
}

cmd_status() {
	need systemctl
	local target unit state pid mem last_ready admin_api_label public_label
	for target in server admin; do
		unit="$(unit_for "$target")"
		if systemctl is-active --quiet "$unit"; then
			state=active
		else
			state="$(systemctl is-active "$unit" 2>/dev/null || true)"
			[ -n "$state" ] || state=unknown
		fi
		pid="$(systemctl show -p MainPID --value "$unit" 2>/dev/null || true)"
		mem="$(systemctl show -p MemoryCurrent --value "$unit" 2>/dev/null || true)"
		printf '%-24s %-10s pid=%-7s mem=%s\n' "$unit" "$state" "${pid:-?}" "${mem:-?}"
	done
	admin_api_label=off
	if [ -n "${GRAMSRV_ADMIN_API_PORT:-}" ]; then
		admin_api_label="$GRAMSRV_ADMIN_API_HOST:$GRAMSRV_ADMIN_API_PORT"
	fi
	public_label=off
	if [ -n "${GRAMSRV_PUBLIC_PORT:-}" ]; then
		public_label="$GRAMSRV_PUBLIC_HOST:$GRAMSRV_PUBLIC_PORT"
	fi
	printf 'ports: mt=%s admin-api=%s admin-ui=%s public-web=%s\n' \
		"$GRAMSRV_MT_HOST:$GRAMSRV_MT_PORT" "$admin_api_label" \
		"$GRAMSRV_ADMIN_UI_HOST:$GRAMSRV_ADMIN_UI_PORT" "$public_label"
	if command -v journalctl >/dev/null 2>&1; then
		last_ready="$(journalctl -u "$GRAMSRV_SERVER_UNIT" -n 500 --no-pager -o short-iso 2>/dev/null |
			grep -F 'telesrv server ready' | tail -n 1 || true)"
		if [ -n "$last_ready" ]; then
			printf 'last ready: %s\n' "$last_ready"
		else
			echo "last ready: not found in recent journal"
		fi
	fi
}

cmd_logs() {
	need journalctl
	local follow=0 lines=200 since="" level="" grep_pat="" target=server
	while [ "$#" -gt 0 ]; do
		case "$1" in
		-f | --follow)
			follow=1
			shift
			;;
		-n | --lines)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			lines="$2"
			shift 2
			;;
		--since)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			since="$2"
			shift 2
			;;
		--level)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			level="$2"
			shift 2
			;;
		--grep)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			grep_pat="$2"
			shift 2
			;;
		--unit)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			target="$2"
			shift 2
			;;
		-h | --help)
			usage
			return 0
			;;
		*)
			die "unknown logs option '$1'"
			;;
		esac
	done
	local unit args min_rank=""
	unit="$(unit_for "$target")"
	args=(-u "$unit" -n "$lines" --no-pager -o short-iso)
	if [ -n "$since" ]; then
		args+=(--since "$since")
	fi
	if [ -n "$level" ]; then
		if [ "$(effective_log_format "$unit")" = "journald" ]; then
			args+=(-p "$(priority_for "$level")")
		else
			min_rank="$(level_rank "$level")"
		fi
	fi
	if [ "$follow" -eq 1 ]; then
		args+=(-f)
	fi

	if [ -n "$grep_pat" ]; then
		if [ "$follow" -eq 1 ]; then
			journalctl "${args[@]}" | strip_duplicate_timestamp | filter_pipeline "$min_rank" | grep --line-buffered -E "$grep_pat"
		else
			journalctl "${args[@]}" | strip_duplicate_timestamp | filter_pipeline "$min_rank" | grep -E "$grep_pat" || true
		fi
	else
		journalctl "${args[@]}" | strip_duplicate_timestamp | filter_pipeline "$min_rank"
	fi
}

cmd_errors() {
	need journalctl
	local target=server
	while [ "$#" -gt 0 ]; do
		case "$1" in
		--unit)
			[ "$#" -ge 2 ] || die "$1 requires a value"
			target="$2"
			shift 2
			;;
		-h | --help)
			usage
			return 0
			;;
		*) die "unknown errors option '$1'" ;;
		esac
	done
	local unit
	unit="$(unit_for "$target")"
	# Collapse identical lines by message/caller after stripping the journald
	# timestamp prefix and PID, keeping first-seen order and an (xN) suffix.
	# journald format maps levels to syslog PRIORITY; console/json do not, so
	# fall back to matching the textual level there.
	if [ "$(effective_log_format "$unit")" = "journald" ]; then
		journalctl -u "$unit" -b -p warning --no-pager -o short-iso 2>/dev/null | dedup_error_lines
	else
		journalctl -u "$unit" -b --no-pager -o short-iso 2>/dev/null |
			strip_duplicate_timestamp | filter_by_level 2 | dedup_error_lines
	fi
}

cmd_restart() {
	need systemctl
	local target="${1:-server}"
	case "$target" in
	all)
		cmd_restart server
		cmd_restart admin
		return 0
		;;
	esac
	local unit
	unit="$(unit_for "$target")"
	systemctl restart "$unit"
	wait_ready "$target"
}

check_tcp() {
	local name="$1" host="$2" port="$3"
	if is_tcp_open "$host" "$port"; then
		printf 'ok   %-12s %s:%s\n' "$name" "$host" "$port"
		return 0
	fi
	printf 'FAIL %-12s %s:%s\n' "$name" "$host" "$port"
	return 1
}

cmd_health() {
	need systemctl
	local fail=0 target unit
	for target in server admin; do
		unit="$(unit_for "$target")"
		if systemctl is-active --quiet "$unit"; then
			echo "ok   unit         $unit active"
		else
			echo "FAIL unit         $unit inactive"
			fail=1
		fi
	done
	check_tcp mtproto "$GRAMSRV_MT_HOST" "$GRAMSRV_MT_PORT" || fail=1
	if [ -n "${GRAMSRV_ADMIN_API_PORT:-}" ]; then
		check_tcp admin-api "$GRAMSRV_ADMIN_API_HOST" "$GRAMSRV_ADMIN_API_PORT" || fail=1
	else
		echo "off  admin-api    disabled (TELESRV_ADMIN_API_ADDR empty)"
	fi
	check_tcp admin-ui "$GRAMSRV_ADMIN_UI_HOST" "$GRAMSRV_ADMIN_UI_PORT" || fail=1
	if [ -n "${GRAMSRV_PUBLIC_PORT:-}" ]; then
		check_tcp public-web "$GRAMSRV_PUBLIC_HOST" "$GRAMSRV_PUBLIC_PORT" || fail=1
	else
		echo "off  public-web   disabled (TELESRV_PUBLIC_LINK_WEB_ADDR empty)"
	fi

	if command -v pg_isready >/dev/null 2>&1; then
		if pg_isready -q -h "$GRAMSRV_POSTGRES_HOST" -p "$GRAMSRV_POSTGRES_PORT"; then
			echo "ok   postgres     $GRAMSRV_POSTGRES_HOST:$GRAMSRV_POSTGRES_PORT"
		else
			echo "FAIL postgres     $GRAMSRV_POSTGRES_HOST:$GRAMSRV_POSTGRES_PORT"
			fail=1
		fi
	elif [[ "$GRAMSRV_POSTGRES_HOST" == /* ]]; then
		if [ -S "$GRAMSRV_POSTGRES_HOST/.s.PGSQL.$GRAMSRV_POSTGRES_PORT" ]; then
			echo "ok   postgres     $GRAMSRV_POSTGRES_HOST:$GRAMSRV_POSTGRES_PORT"
		else
			echo "FAIL postgres     $GRAMSRV_POSTGRES_HOST:$GRAMSRV_POSTGRES_PORT"
			fail=1
		fi
	else
		check_tcp postgres "$GRAMSRV_POSTGRES_HOST" "$GRAMSRV_POSTGRES_PORT" || fail=1
	fi
	if command -v redis-cli >/dev/null 2>&1; then
		local redis_password redis_output
		redis_password="$(resolve_cfg TELESRV_REDIS_PASSWORD "")"
		if [ -n "$redis_password" ]; then
			redis_output="$(REDISCLI_AUTH="$redis_password" redis-cli -h "$GRAMSRV_REDIS_HOST" -p "$GRAMSRV_REDIS_PORT" ping 2>/dev/null || true)"
		else
			redis_output="$(redis-cli -h "$GRAMSRV_REDIS_HOST" -p "$GRAMSRV_REDIS_PORT" ping 2>/dev/null || true)"
		fi
		if [ "$redis_output" = "PONG" ]; then
			echo "ok   redis        $GRAMSRV_REDIS_HOST:$GRAMSRV_REDIS_PORT"
		else
			echo "FAIL redis        $GRAMSRV_REDIS_HOST:$GRAMSRV_REDIS_PORT"
			fail=1
		fi
	else
		check_tcp redis "$GRAMSRV_REDIS_HOST" "$GRAMSRV_REDIS_PORT" || fail=1
	fi
	return "$fail"
}

install_binary() {
	local src="$1" dest="$2"
	local tmp="${dest}.new.$$"
	cp "$src" "$tmp"
	if [ -e "$dest" ]; then
		chmod --reference="$dest" "$tmp" 2>/dev/null || chmod 0755 "$tmp"
		chown --reference="$dest" "$tmp" 2>/dev/null || true
	else
		chmod 0755 "$tmp"
	fi
	mv -f "$tmp" "$dest"
}

cmd_deploy() {
	need systemctl
	need journalctl
	local src="" target=server no_restart=0
	while [ "$#" -gt 0 ]; do
		case "$1" in
		--admin)
			target=admin
			shift
			;;
		--no-restart)
			no_restart=1
			shift
			;;
		-h | --help)
			usage
			return 0
			;;
		-*)
			die "unknown deploy option '$1'"
			;;
		*)
			[ -z "$src" ] || die "deploy takes exactly one binary path"
			src="$1"
			shift
			;;
		esac
	done
	[ -n "$src" ] || die "deploy requires a binary path"
	[ -f "$src" ] || die "binary not found: $src"
	[ -s "$src" ] || die "binary is empty: $src"
	local dest backup stamp unit
	dest="$(bin_for "$target")"
	stamp="$(date -u +%Y%m%dT%H%M%SZ)"
	backup="${dest}.pre-${stamp}"
	if [ -e "$dest" ]; then
		cp -a "$dest" "$backup"
		echo "backup: $backup"
	fi
	install_binary "$src" "$dest"
	echo "installed: $dest"
	if [ "$no_restart" -eq 1 ]; then
		echo "skipped restart (--no-restart)"
		return 0
	fi
	unit="$(unit_for "$target")"
	if ! systemctl restart "$unit"; then
		echo "restart failed" >&2
		rollback_to "$target" "$backup" || true
		return 1
	fi
	if wait_ready "$target"; then
		return 0
	fi
	echo "deploy verification failed; rolling back" >&2
	if rollback_to "$target" "$backup"; then
		echo "deployment rejected; previous binary restored" >&2
	else
		echo "deployment rejected and rollback failed; manual recovery required" >&2
	fi
	return 1
}

rollback_to() {
	local target="$1" backup="$2" unit
	unit="$(unit_for "$target")"
	if [ ! -e "$backup" ]; then
		echo "no backup to restore" >&2
		return 1
	fi
	local dest
	dest="$(bin_for "$target")"
	install_binary "$backup" "$dest"
	printf '%s\n' "${backup##*.pre-}" >"$GRAMSRV_BIN_DIR/.last-rollback"
	echo "restored: $dest <- $backup"
	systemctl restart "$unit"
	wait_ready "$target"
}

cmd_rollback() {
	need systemctl
	need journalctl
	local target=server
	while [ "$#" -gt 0 ]; do
		case "$1" in
		--admin)
			target=admin
			shift
			;;
		-h | --help)
			usage
			return 0
			;;
		*) die "unknown rollback option '$1'" ;;
		esac
	done
	local dest backup
	dest="$(bin_for "$target")"
	backup="$(ls -1t "${dest}".pre-* 2>/dev/null | head -n 1 || true)"
	[ -n "$backup" ] || die "no ${dest}.pre-* backups found"
	rollback_to "$target" "$backup"
}

cmd_backup() {
	local script="$GRAMSRV_DIR/scripts/backup.sh"
	[ -f "$script" ] || die "backup script not found: $script"
	if [ -x "$script" ]; then
		exec "$script" "$@"
	fi
	exec bash "$script" "$@"
}

main() {
	local cmd="${1:-}"
	if [ "$#" -gt 0 ]; then
		shift
	fi
	init_endpoints
	case "$cmd" in
	status) cmd_status "$@" ;;
	logs) cmd_logs "$@" ;;
	errors) cmd_errors "$@" ;;
	restart) cmd_restart "$@" ;;
	health) cmd_health "$@" ;;
	deploy) cmd_deploy "$@" ;;
	rollback) cmd_rollback "$@" ;;
	backup) cmd_backup "$@" ;;
	version) echo "gramsrvctl 1.0.0" ;;
	"" | -h | --help | help)
		usage
		;;
	*) die "unknown command '$cmd' (run 'gramsrvctl help')" ;;
	esac
}

main "$@"
