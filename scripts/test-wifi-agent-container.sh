#!/usr/bin/env bash
# Checks the Wi-Fi agent's container files. --rule also tests the polkit rule on a NetworkManager of its own; CI leaves it out, so run it by hand.
# No container here gets this computer's network, D-Bus or Wi-Fi card. Needs Docker with Compose.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
agent_dir=$root/deploy/docker/agent
tag=wifi-agent-test-$$
image=shelly-provisioner:$tag
nm_image=shelly-nm-rule-test:$tag
manager=http://127.0.0.1:9 # nothing listens: no case here needs a server
releases=(bookworm trixie) # the host releases whose NetworkManager --rule tries
expected="org.freedesktop.NetworkManager.network-control:yes
org.freedesktop.NetworkManager.settings.modify.system:yes
org.freedesktop.NetworkManager.wifi.scan:yes"

cleanup() {
	docker rm -f -v "$tag-nocard" "$tag-nobus" >/dev/null 2>&1 || true
	for release in "${releases[@]}"; do
		docker rm -f -v "$tag-nm-$release" >/dev/null 2>&1 || true
		docker volume rm "$tag-bus-$release" >/dev/null 2>&1 || true
		docker rmi "$nm_image-$release" >/dev/null 2>&1 || true
	done
	docker rmi "$image" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}
want() { # text, part
	[[ $1 == *"$2"* ]] || fail "expected '$2' in: $1"
}
wait_for() { # seconds, command...
	local end=$((SECONDS + $1))
	shift
	until "$@" >/dev/null 2>&1; do
		((SECONDS < end)) || return 1
		sleep 1
	done
}
compose() {
	env -u SHELLY_API_URL -u SHELLY_NETWORK_INTERFACE "$@" docker compose -f "$agent_dir/compose.yaml" config -q
}

echo "== the Compose file"
compose SHELLY_API_URL=https://manager.invalid SHELLY_NETWORK_INTERFACE=wlan1
if compose SHELLY_NETWORK_INTERFACE=wlan1 2>/dev/null; then fail "the Compose file accepts no server address"; fi
if compose SHELLY_API_URL=https://manager.invalid 2>/dev/null; then fail "the Compose file accepts no card"; fi

echo "== the image"
docker build -q -f "$root/deploy/docker/Dockerfile.provisioner" -t "$image" "$root" >/dev/null
alone=(--network none --cap-drop ALL --read-only) # as the Compose file and the package's pod run it
out=$(docker run --rm "${alone[@]}" "$image" sh -c 'id -u && nmcli --version')
echo "$out"
[[ ${out%%$'\n'*} == 10001 ]] || fail "the image's user is not uid 10001: $out"
want "$out" "nmcli tool, version"

echo "== no card named"
status=0
out=$(timeout 60 docker run --rm --name "$tag-nocard" "${alone[@]}" -e SHELLY_API_URL="$manager" "$image" 2>&1) || status=$?
# 1 is the agent's refusal; 0 means it started, 124 that it named no card and did not stop.
((status == 1)) || fail "with no card named the agent ended with status $status, not 1: $out"
want "$out" "no Wi-Fi card named"

echo "== a card named, no D-Bus"
docker run -d --name "$tag-nobus" "${alone[@]}" -e SHELLY_API_URL="$manager" -e SHELLY_NETWORK_INTERFACE=wlan1 "$image" >/dev/null
nobus_says() { docker logs "$tag-nobus" 2>&1 | grep -F "cannot be read with nmcli (is NetworkManager running?)"; }
wait_for 60 nobus_says || fail "no NetworkManager message: $(docker logs "$tag-nobus" 2>&1)"
docker rm -f -v "$tag-nobus" >/dev/null

[[ ${1:-} == --rule ]] || {
	echo "OK (the rule was not tested: pass --rule)"
	exit 0
}

profile=(connection add save no type wifi ifname wlan1 con-name shelly-provisioner-wlan1 ssid shelly-test
	autoconnect no connection.stable-id shelly-provisioner ipv4.never-default yes ipv4.ignore-auto-routes yes
	ipv4.ignore-auto-dns yes ipv4.route-metric 20000 ipv6.method disabled)

# The agent image's own nmcli, as the given user. The shared process namespace lets NetworkManager see the
# caller, as the host's does for a container.
as() { # uid, command...
	local uid=$1
	shift
	docker run --rm "${alone[@]}" --user "$uid:$uid" --pid "container:$tag-nm-$release" -v "$tag-bus-$release:/run/dbus" \
		-e SHELLY_NETWORK_INTERFACE=wlan1 "$image" "$@"
}
permissions() { as "$1" nmcli -t general permissions | sort; }
changed() { [[ $(permissions 10001) != "$before" ]]; }

for release in "${releases[@]}"; do
	echo "== the host rule, on a D-Bus, polkit and NetworkManager of Debian $release, this test's own"
	docker build -q -t "$nm_image-$release" - >/dev/null <<EOF
FROM debian:$release-slim
RUN apt-get update && apt-get install -y --no-install-recommends dbus polkitd network-manager && rm -rf /var/lib/apt/lists/*
RUN useradd --system --uid 10002 --no-create-home other
EOF
	docker volume create "$tag-bus-$release" >/dev/null
	docker run -d --name "$tag-nm-$release" --network none -v "$tag-bus-$release:/run/dbus" "$nm_image-$release" \
		sh -c 'dbus-daemon --system --fork && { /usr/lib/polkit-1/polkitd --no-debug & exec NetworkManager --no-daemon; }' >/dev/null
	wait_for 60 as 10002 nmcli -t general status ||
		fail "NetworkManager did not start: $(docker logs "$tag-nm-$release" 2>&1)"
	docker exec "$tag-nm-$release" NetworkManager --version

	# The guide quotes this message for a host without the agent's user.
	if out=$(as 10001 nmcli general status 2>&1); then fail "a host without the agent's user answered it"; fi
	echo "a host without the agent's user: $out"
	want "$out" "Could not create NMClient object: The connection is closed."
	docker exec "$tag-nm-$release" useradd --system --uid 10001 --no-create-home shelly-agent

	before=$(permissions 10001)
	other_before=$(permissions 10002)
	want "$before" "org.freedesktop.NetworkManager.network-control:"
	docker cp "$agent_dir/50-shelly-agent.rules" "$tag-nm-$release:/etc/polkit-1/rules.d/50-shelly-agent.rules"
	wait_for 30 changed || fail "the rule changes nothing: $(docker logs "$tag-nm-$release" 2>&1)"
	after=$(permissions 10001)
	differs=$(comm -13 <(echo "$before") <(echo "$after"))
	echo "changed by the rule:"
	echo "$differs"
	[[ $differs == "$expected" ]] || fail "the rule changes something else than the three actions"
	[[ $(permissions 10002) == "$other_before" ]] || fail "the rule changes another user's rights"

	if out=$(as 10002 nmcli "${profile[@]}" 2>&1); then fail "a user without the rule added a profile"; fi
	echo "without the rule: $out"
	as 10001 nmcli "${profile[@]}"
	as 10001 nmcli connection delete shelly-provisioner-wlan1

	out=$(as 10001 ./shelly-provisioner status 2>&1)
	want "$out" "the Wi-Fi card wlan1 named in network.interface is not there"
done
echo "OK in ${SECONDS} s"
