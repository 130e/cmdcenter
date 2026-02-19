#! /bin/bash

PORT=$1
RUN_ID=$2
echo "starting client on port $PORT for run $RUN_ID"

iperf3 -c 127.0.0.1 -p $PORT -t 10 -b 10M