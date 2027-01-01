#!/usr/bin/env bash
set -euo pipefail
umask 077

rollback_mode=0
version=""
if [[ $# == 1 && $1 == --rollback ]]; then
  rollback_mode=1
elif [[ $# == 1 && $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  version=$1
else
  echo 'Usage: draarl-deploy <vMAJOR.MINOR.PATCH[-prerelease] | --rollback>' >&2
  exit 2
fi
source "${DRAARL_DEPLOY_CONFIG:-/etc/draarl-deploy.conf}"

archive=DraARL-linux-amd64.tar.gz
state_dir=${STATE_DIR:-/var/lib/draarl-deploy}
min_free_mb=${MIN_FREE_MB:-200}
stop_attempts=${STOP_ATTEMPTS:-30}
stop_interval=${STOP_INTERVAL:-1}
health_stability_delay=${HEALTH_STABILITY_DELAY:-3}
migration_check_timeout=${MIGRATION_CHECK_TIMEOUT:-60}
migration_log_keep=${MIGRATION_LOG_KEEP:-20}
force_migrate=${FORCE_MIGRATE:-0}
master_bin=${MASTER_BIN:-/usr/local/sbin/draarl-master}
master_ctl_sock=${MASTER_CTL_SOCK:-}
hotreload_quiet_ms=${HOTRELOAD_QUIET_MS:-400}
hotreload_max_quiet_wait_ms=${HOTRELOAD_MAX_QUIET_WAIT_MS:-2500}

install -d -m 0700 "$state_dir"
exec 9>"$state_dir/deploy.lock"
flock -w 300 9
if [[ -e $state_dir/deployment-failed ]]; then
  echo "Review the previous database migration failure in $state_dir before deploying again" >&2
  exit 1
fi

check_free_space() {
  local dir=$1
  if ! [[ $min_free_mb =~ ^[0-9]+$ ]]; then
    echo "Invalid MIN_FREE_MB value: $min_free_mb" >&2
    exit 1
  fi
  if (( min_free_mb == 0 )); then
    return 0
  fi
  local avail
  avail=$(df -Pm "$dir" | awk 'NR==2 {print $4}')
  if ! [[ $avail =~ ^[0-9]+$ ]]; then
    echo "Unable to determine free disk space for $dir" >&2
    exit 1
  fi
  if (( avail < min_free_mb )); then
    echo "Insufficient free disk space on $dir: ${avail}MB available, ${min_free_mb}MB required" >&2
    exit 1
  fi
}

write_state_file() {
  local target=$1
  local content=$2
  local tmp="${target}.next.$$"
  printf '%s\n' "$content" > "$tmp"
  mv -f "$tmp" "$target"
}

seconds_to_ms() {
  awk -v s="$1" 'BEGIN { printf "%d", (s * 1000) + 0.5 }'
}

restore_previous_binary() {
  if [[ -e $state_dir/server.previous ]]; then
    cp -p "$state_dir/server.previous" "$rollback_tmp"
    mv -f "$rollback_tmp" "$APP_DIR/server"
  fi
}

prune_migration_logs() {
  local keep=$migration_log_keep
  if ! [[ $keep =~ ^[0-9]+$ ]] || (( keep <= 0 )); then
    return 0
  fi
  shopt -s nullglob
  local logs=("$state_dir"/migration-*.log)
  shopt -u nullglob
  if (( ${#logs[@]} <= keep )); then
    return 0
  fi
  local old_log
  while IFS= read -r old_log; do
    [[ -n $old_log ]] && rm -f -- "$old_log"
  done < <(ls -1t -- "${logs[@]}" | tail -n "+$((keep + 1))")
}

supervisor() {
  timeout 60 "$SUPERVISORCTL" -c "$SUPERVISOR_CONFIG" "$@" "$SUPERVISOR_PROGRAM"
}

supervisor_state() {
  local out
  # Supervisor 4.x exits 3 when a program is STOPPED.
  out=$(supervisor status 2>/dev/null || true)
  printf '%s\n' "$out" | awk '{print $2; exit}'
}

wait_stopped() {
  local attempt state
  for ((attempt=0; attempt<stop_attempts; attempt++)); do
    state=$(supervisor_state)
    case "$state" in
      STOPPED|EXITED|FATAL) return 0 ;;
    esac
    sleep "$stop_interval"
  done
  echo "Supervisor program $SUPERVISOR_PROGRAM did not reach STOPPED state (last=${state:-unknown})" >&2
  return 1
}

ready() {
  local expected=$1
  local state health_body version_body
  state=$(supervisor_state)
  [[ $state == RUNNING ]] || return 1
  health_body=$(curl --fail --silent --max-time 3 "$HEALTH_URL") || return 1
  printf '%s' "$health_body" | grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' || return 1
  version_body=$(curl --fail --silent --max-time 3 "$VERSION_URL") || return 1
  printf '%s' "$version_body" | grep -F '"version":"'"$expected"'"' >/dev/null
}

wait_ready() {
  local expected=$1
  local attempt
  local healthy=0
  for ((attempt=0; attempt<${HEALTH_ATTEMPTS:-30}; attempt++)); do
    if ready "$expected"; then
      healthy=1
      break
    fi
    sleep "${HEALTH_INTERVAL:-2}"
  done
  (( healthy )) || return 1
  if awk "BEGIN {exit !(${health_stability_delay} > 0)}"; then
    sleep "$health_stability_delay"
    if ! ready "$expected"; then
      echo "Stability re-check failed for $expected after ${health_stability_delay}s" >&2
      return 1
    fi
  fi
  return 0
}

if [[ ! -r $APP_CONFIG ]]; then
  echo "Application config is not readable: $APP_CONFIG" >&2
  exit 1
fi
check_free_space "$APP_DIR"
check_free_space "$state_dir"

run_rollback() {
  local rb_stage rb_tmp rb_stopped rb_replaced current_version target_version
  local prev_help prev_supports_check prev_supports_hotreload check_output check_rc
  local health_interval_ms stability_delay_ms reload_output reload_rc rb_mode
  if [[ ! -f $state_dir/server.previous ]]; then
    echo "No previous binary found at $state_dir/server.previous; cannot roll back" >&2
    exit 1
  fi
  current_version=$("$APP_DIR/server" -v | sed -n 's/^DraARL version \([^ ]*\) .*/\1/p')
  target_version=$("$state_dir/server.previous" -v | sed -n 's/^DraARL version \([^ ]*\) .*/\1/p')
  if [[ -z $current_version || -z $target_version ]]; then
    echo "Unable to determine current or previous binary version" >&2
    exit 1
  fi
  if cmp -s "$APP_DIR/server" "$state_dir/server.previous" && ready "$target_version"; then
    echo "Already running $target_version"
    exit 0
  fi

  prev_help=$("$state_dir/server.previous" -h 2>&1 || true)
  prev_supports_check=0
  if printf '%s\n' "$prev_help" | grep -F -- '-migrate-check' >/dev/null; then
    prev_supports_check=1
  fi
  prev_supports_hotreload=0
  if printf '%s\n' "$prev_help" | grep -F -- '-capabilities' >/dev/null; then
    local prev_caps
    prev_caps=$("$state_dir/server.previous" -capabilities 2>/dev/null || true)
    if printf '%s\n' "$prev_caps" | grep -Eq '(^|,)hotreload-v1(,|$)'; then
      prev_supports_hotreload=1
    fi
  fi

  if ((prev_supports_check)); then
    set +e
    check_output=$(timeout "$migration_check_timeout" "$state_dir/server.previous" -c "$APP_CONFIG" -migrate-check 2>&1)
    check_rc=$?
    set -e
    if (( check_rc != 0 )); then
      echo "Rollback aborted: previous binary ($target_version) migrate-check failed (exit $check_rc); service was not stopped" >&2
      [[ -n $check_output ]] && printf '%s\n' "$check_output" >&2
      exit 1
    fi
    if [[ -n $check_output ]]; then
      echo "Rollback pre-check: $check_output"
    fi
  fi

  rb_stage=$(mktemp -d "$APP_DIR/.draarl-rollback.XXXXXX")
  rb_tmp="$APP_DIR/.server.rollback.$$"
  rb_stopped=0
  rb_replaced=0
  rb_finish() {
    local rc=$?
    trap - EXIT HUP INT TERM
    if ((rb_stopped)); then
      if ((rb_replaced)) && [[ -f $rb_stage/server.before-rollback ]]; then
        supervisor stop || true
        wait_stopped || true
        cp -p "$rb_stage/server.before-rollback" "$rb_tmp"
        mv -f "$rb_tmp" "$APP_DIR/server"
      fi
      if supervisor start && wait_ready "$current_version"; then
        echo "Restored service $current_version after rollback failure" >&2
      else
        echo "Restoring $current_version after rollback failure needs operator attention" >&2
      fi
    fi
    rm -f -- "$rb_tmp"
    rm -rf -- "$rb_stage"
    exit "$rc"
  }
  trap rb_finish EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM

  cp -p "$APP_DIR/server" "$rb_stage/server.before-rollback"
  cp -p "$state_dir/server.previous" "$rb_stage/server.target"
  chmod --reference="$APP_DIR/server" "$rb_stage/server.target"
  chown --reference="$APP_DIR/server" "$rb_stage/server.target"

  rb_mode=cold-restart
  if ((prev_supports_hotreload)) && [[ -n $master_ctl_sock && -S $master_ctl_sock && -x $master_bin ]]; then
    health_interval_ms=$(seconds_to_ms "${HEALTH_INTERVAL:-2}")
    stability_delay_ms=$(seconds_to_ms "$health_stability_delay")
    mv -f "$rb_stage/server.target" "$APP_DIR/server"
    rb_replaced=1
    set +e
    reload_output=$("$master_bin" -ctl "$master_ctl_sock" -reload \
      -expect-version "$target_version" \
      -health-url "$HEALTH_URL" \
      -version-url "$VERSION_URL" \
      -health-attempts "${HEALTH_ATTEMPTS:-30}" \
      -health-interval-ms "$health_interval_ms" \
      -stability-delay-ms "$stability_delay_ms" \
      -quiet-window-ms "$hotreload_quiet_ms" \
      -max-quiet-wait-ms "$hotreload_max_quiet_wait_ms" 2>&1)
    reload_rc=$?
    set -e
    if (( reload_rc == 0 )); then
      cp -p "$rb_stage/server.before-rollback" "$state_dir/server.previous.next"
      mv -f "$state_dir/server.previous.next" "$state_dir/server.previous"
      write_state_file "$state_dir/current-version" "$target_version"
      rb_stopped=0
      echo "Rolled back to $target_version (mode=hot-reload, previous=$current_version, detail=${reload_output})"
      exit 0
    elif (( reload_rc == 20 )); then
      cp -p "$rb_stage/server.before-rollback" "$rb_tmp"
      mv -f "$rb_tmp" "$APP_DIR/server"
      echo "Rollback hot-reload aborted during standby warmup; service $current_version stayed online uninterrupted" >&2
      [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
      exit 1
    elif (( reload_rc == 21 )); then
      cp -p "$rb_stage/server.before-rollback" "$rb_tmp"
      mv -f "$rb_tmp" "$APP_DIR/server"
      echo "Rollback hot-reload failed after handoff; attempting recovery of $current_version" >&2
      [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
      if "$master_bin" -ctl "$master_ctl_sock" -recover \
        -expect-version "$current_version" \
        -health-url "$HEALTH_URL" \
        -version-url "$VERSION_URL" \
        -health-attempts "${HEALTH_ATTEMPTS:-30}" \
        -health-interval-ms "$health_interval_ms" \
        -stability-delay-ms "$stability_delay_ms"; then
        echo "Recovered service $current_version via draarl-master" >&2
      elif supervisor restart && wait_ready "$current_version"; then
        echo "Recovered service $current_version via Supervisor restart" >&2
      else
        echo "Recovery of $current_version needs operator attention" >&2
      fi
      exit 1
    elif (( reload_rc == 22 )); then
      echo "Listen address changed during rollback; falling back to cold Supervisor restart" >&2
      [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
      cp -p "$APP_DIR/server" "$rb_stage/server.target"
      cp -p "$rb_stage/server.before-rollback" "$rb_tmp"
      mv -f "$rb_tmp" "$APP_DIR/server"
      rb_replaced=0
    else
      cp -p "$rb_stage/server.before-rollback" "$rb_tmp"
      mv -f "$rb_tmp" "$APP_DIR/server"
      echo "Rollback hot-reload failed unexpectedly (exit $reload_rc)" >&2
      [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
      if ! ready "$current_version"; then
        supervisor restart && wait_ready "$current_version" || true
      fi
      exit 1
    fi
  fi

  rb_stopped=1
  supervisor stop
  wait_stopped
  mv -f "$rb_stage/server.target" "$APP_DIR/server"
  rb_replaced=1
  supervisor start
  if ! wait_ready "$target_version"; then
    echo "Readiness/version check failed during rollback to $target_version" >&2
    exit 1
  fi
  cp -p "$rb_stage/server.before-rollback" "$state_dir/server.previous.next"
  mv -f "$state_dir/server.previous.next" "$state_dir/server.previous"
  write_state_file "$state_dir/current-version" "$target_version"
  rb_stopped=0
  echo "Rolled back to $target_version (mode=$rb_mode, previous=$current_version)"
  exit 0
}

if ((rollback_mode)); then
  run_rollback
fi

stage=$(mktemp -d "$APP_DIR/.draarl-deploy.XXXXXX")
rollback_tmp="$APP_DIR/.server.rollback.$$"
stopped=0
migration_started=0
binary_replaced=0
previous_version=""
migration_log=""
finish() {
  local result=$?
  trap - EXIT HUP INT TERM
  if ((stopped)); then
    if ((migration_started)); then
      supervisor stop || true
      wait_stopped || true
      printf 'version=%s\nprevious_version=%s\nlog=%s\n' "$version" "$previous_version" "$migration_log" > "$state_dir/deployment-failed"
      echo "Deployment stopped after database migration began. Log: $migration_log" >&2
      echo 'Service remains stopped for recovery; database and older program versions must be reviewed together' >&2
    else
      if ((binary_replaced)); then
        supervisor stop || true
        wait_stopped || true
        if [[ -e $state_dir/server.previous ]]; then
          cp -p "$state_dir/server.previous" "$rollback_tmp"
          mv -f "$rollback_tmp" "$APP_DIR/server"
        fi
      fi
      if [[ -n $previous_version ]] && supervisor start && wait_ready "$previous_version"; then
        echo "Restored service $previous_version; database migration was not started" >&2
      else
        echo 'Restoring the previous service needs operator attention' >&2
      fi
    fi
  fi
  rm -f -- "$rollback_tmp"
  rm -rf -- "$stage"
  exit "$result"
}
trap finish EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# The runner downloads the Release; production receives a checksum line and the
# archive over authenticated SSH, without a second GitHub download.
read -r expected_hash _
[[ $expected_hash =~ ^[[:xdigit:]]{64}$ ]]
cat > "$stage/$archive"
printf '%s  %s\n' "$expected_hash" "$stage/$archive" | sha256sum --check --status
tar -xOf "$stage/$archive" ./DraARL-linux-amd64 > "$stage/server.next"
chmod --reference="$APP_DIR/server" "$stage/server.next"
chown --reference="$APP_DIR/server" "$stage/server.next"
candidate_version=$("$stage/server.next" -v)
[[ $candidate_version == "DraARL version $version (build time: "* ]]

if [[ -n $master_ctl_sock && -r $master_bin ]] && tar -tzf "$stage/$archive" ./DraARL-master-linux-amd64 >/dev/null 2>&1; then
  tar -xOf "$stage/$archive" ./DraARL-master-linux-amd64 > "$stage/master.next"
  if ! cmp -s "$master_bin" "$stage/master.next"; then
    old_master_hash=$(sha256sum "$master_bin" | awk '{print substr($1,1,12)}')
    new_master_hash=$(sha256sum "$stage/master.next" | awk '{print substr($1,1,12)}')
    echo "NOTICE: DraARL-master-linux-amd64 in release differs from installed $master_bin (installed=$old_master_hash release=$new_master_hash); upgrade it manually as root when convenient."
  fi
  rm -f -- "$stage/master.next"
fi

if cmp -s "$APP_DIR/server" "$stage/server.next" && ready "$version"; then
  echo "Already running $version"
  exit 0
fi

candidate_help=$("$stage/server.next" -h 2>&1 || true)
printf '%s\n' "$candidate_help" | grep -F -- '-migrate-only' >/dev/null

supports_hotreload=0
if printf '%s\n' "$candidate_help" | grep -F -- '-capabilities' >/dev/null; then
  candidate_caps=$("$stage/server.next" -capabilities 2>/dev/null || true)
  if printf '%s\n' "$candidate_caps" | grep -Eq '(^|,)hotreload-v1(,|$)'; then
    supports_hotreload=1
  fi
fi

supports_migrate_check=0
if printf '%s\n' "$candidate_help" | grep -F -- '-migrate-check' >/dev/null && \
   printf '%s\n' "$candidate_help" | grep -F -- '-schema-fingerprint' >/dev/null; then
  supports_migrate_check=1
fi

recorded_fingerprint=""
if [[ -r $state_dir/schema-fingerprint ]]; then
  recorded_fingerprint=$(tr -d '[:space:]' < "$state_dir/schema-fingerprint")
fi

candidate_fingerprint=""
need_migration=1
migration_reason="legacy binary fallback"
if ((supports_migrate_check)); then
  candidate_fingerprint=$("$stage/server.next" -schema-fingerprint | tr -d '[:space:]')
  if ! [[ $candidate_fingerprint =~ ^v[0-9]+:[[:xdigit:]]{64}$ ]]; then
    echo "Invalid schema fingerprint output from candidate binary: $candidate_fingerprint" >&2
    exit 1
  fi
  set +e
  check_output=$(timeout "$migration_check_timeout" "$stage/server.next" -c "$APP_CONFIG" -migrate-check 2>&1)
  check_rc=$?
  set -e
  if (( check_rc == 0 )); then
    if [[ $force_migrate == 1 ]]; then
      need_migration=1
      migration_reason="forced by FORCE_MIGRATE=1"
    elif [[ -z $recorded_fingerprint ]]; then
      need_migration=1
      migration_reason="no recorded schema fingerprint"
    elif [[ $recorded_fingerprint != "$candidate_fingerprint" ]]; then
      need_migration=1
      migration_reason="schema fingerprint changed"
    else
      need_migration=0
      migration_reason="schema up to date and fingerprint matched"
    fi
  elif (( check_rc == 10 )); then
    need_migration=1
    migration_reason="database check reported migration required"
  else
    echo "Database migration pre-check failed (exit $check_rc); service was not stopped" >&2
    if [[ -n $check_output ]]; then
      printf '%s\n' "$check_output" >&2
    fi
    exit 1
  fi
  if [[ -n $check_output ]]; then
    echo "Migration pre-check: $check_output"
  fi
else
  migration_reason="candidate binary does not support -migrate-check"
fi

previous_version=$("$APP_DIR/server" -v | sed -n 's/^DraARL version \([^ ]*\) .*/\1/p')
[[ -n $previous_version ]]
cp -p "$APP_DIR/server" "$state_dir/server.previous.next"
mv -f "$state_dir/server.previous.next" "$state_dir/server.previous"
migration_log="$state_dir/migration-$version.log"
migration_status=skipped
need_binary_mv=1

# Route B: zero-downtime hot reload via draarl-master when no DB migration is needed.
if (( ! need_migration && supports_hotreload )) && [[ -n $master_ctl_sock && -S $master_ctl_sock && -x $master_bin ]]; then
  health_interval_ms=$(seconds_to_ms "${HEALTH_INTERVAL:-2}")
  stability_delay_ms=$(seconds_to_ms "$health_stability_delay")
  mv -f "$stage/server.next" "$APP_DIR/server"
  binary_replaced=1
  need_binary_mv=0
  set +e
  reload_output=$("$master_bin" -ctl "$master_ctl_sock" -reload \
    -expect-version "$version" \
    -health-url "$HEALTH_URL" \
    -version-url "$VERSION_URL" \
    -health-attempts "${HEALTH_ATTEMPTS:-30}" \
    -health-interval-ms "$health_interval_ms" \
    -stability-delay-ms "$stability_delay_ms" \
    -quiet-window-ms "$hotreload_quiet_ms" \
    -max-quiet-wait-ms "$hotreload_max_quiet_wait_ms" 2>&1)
  reload_rc=$?
  set -e
  if (( reload_rc == 0 )); then
    write_state_file "$state_dir/current-version" "$version"
    stopped=0
    echo "Deployed $version (mode=hot-reload, previous=$previous_version, migration=skipped, reason=$migration_reason, schema=${candidate_fingerprint:-legacy}, detail=${reload_output})"
    exit 0
  elif (( reload_rc == 20 )); then
    restore_previous_binary
    echo "Hot reload aborted during standby warmup; old service $previous_version stayed online uninterrupted" >&2
    [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
    exit 1
  elif (( reload_rc == 21 )); then
    restore_previous_binary
    echo "Hot reload failed after handoff; attempting recovery of $previous_version" >&2
    [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
    if "$master_bin" -ctl "$master_ctl_sock" -recover \
      -expect-version "$previous_version" \
      -health-url "$HEALTH_URL" \
      -version-url "$VERSION_URL" \
      -health-attempts "${HEALTH_ATTEMPTS:-30}" \
      -health-interval-ms "$health_interval_ms" \
      -stability-delay-ms "$stability_delay_ms"; then
      echo "Recovered service $previous_version via draarl-master" >&2
    elif supervisor restart && wait_ready "$previous_version"; then
      echo "Recovered service $previous_version via Supervisor restart" >&2
    else
      echo "Recovery of $previous_version needs operator attention" >&2
    fi
    exit 1
  elif (( reload_rc == 22 )); then
    echo "Listen address changed; falling back to cold Supervisor restart" >&2
    [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
    cp -p "$APP_DIR/server" "$stage/server.next"
    restore_previous_binary
    binary_replaced=0
    need_binary_mv=1
  else
    restore_previous_binary
    echo "Hot reload failed unexpectedly (exit $reload_rc)" >&2
    [[ -n $reload_output ]] && printf '%s\n' "$reload_output" >&2
    if ! ready "$previous_version"; then
      supervisor restart && wait_ready "$previous_version" || true
    fi
    exit 1
  fi
fi

stopped=1
supervisor stop
wait_stopped
if ((need_migration)); then
  migration_started=1
  if ! timeout "${MIGRATION_TIMEOUT:-300}" "$stage/server.next" -c "$APP_CONFIG" -migrate-only > "$migration_log" 2>&1; then
    echo "Database migration failed; see $migration_log" >&2
    exit 1
  fi
  if [[ -n $candidate_fingerprint ]]; then
    write_state_file "$state_dir/schema-fingerprint" "$candidate_fingerprint"
  fi
  prune_migration_logs
  migration_status=applied
fi

if ((need_binary_mv)); then
  mv -f "$stage/server.next" "$APP_DIR/server"
  binary_replaced=1
fi
supervisor start
if ! wait_ready "$version"; then
  echo "Readiness/version check failed for $version" >&2
  exit 1
fi
write_state_file "$state_dir/current-version" "$version"
stopped=0
echo "Deployed $version (mode=cold-restart, previous=$previous_version, migration=$migration_status, reason=$migration_reason, schema=${candidate_fingerprint:-legacy})"
