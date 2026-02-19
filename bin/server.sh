#! /bin/bash

PORT=$1
RUN_ID=$2
echo "starting server on port $PORT for run $RUN_ID"

iperf3 -s -p $PORT