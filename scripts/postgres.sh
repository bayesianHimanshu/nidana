# Starts a throwaway Postgres in a container on this machine. Other scripts load
# this file with "source"; it does nothing by itself.

# Makes up a password for the superuser and for each service.
password() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }
POSTGRES_PASSWORD=$(password)
INVENTORY_DB_PASSWORD=$(password)
PAYMENTS_DB_PASSWORD=$(password)

# start_postgres <container> <port> [<nerdctl option>...]
#
# Starts the same image as the cluster, with the same databases and roles, on
# 127.0.0.1 only, and waits until it is ready. The caller removes the container.
start_postgres() {
	local container=$1 port=$2
	shift 2
	local image
	image=$(sed -n 's/^ *image: *//p' shop/deploy/postgres.yaml)

	# "-e NAME" without a value passes on the variable, so the passwords are not
	# in the arguments, where everyone on this machine can see them.
	POSTGRES_PASSWORD=$POSTGRES_PASSWORD \
	INVENTORY_DB_PASSWORD=$INVENTORY_DB_PASSWORD \
	PAYMENTS_DB_PASSWORD=$PAYMENTS_DB_PASSWORD \
	POSTGRES_INITDB_ARGS=--auth-host=scram-sha-256 \
		nerdctl run -d --name "$container" -p "127.0.0.1:$port:5432" \
		-e POSTGRES_PASSWORD -e INVENTORY_DB_PASSWORD -e PAYMENTS_DB_PASSWORD -e POSTGRES_INITDB_ARGS \
		-v "$PWD/shop/deploy/postgres-init.sql:/docker-entrypoint-initdb.d/postgres-init.sql:ro" \
		"$@" "$image" >/dev/null || return 1

	# While it sets itself up, Postgres does not listen on 127.0.0.1 yet.
	local _
	for _ in {1..150}; do
		if nerdctl exec "$container" pg_isready -q -h 127.0.0.1 -U postgres 2>/dev/null; then
			return 0
		fi
		sleep 0.2
	done
	echo "Postgres did not get ready. Its last log lines:" >&2
	nerdctl logs "$container" 2>&1 | tail -n 20 >&2
	return 1
}
