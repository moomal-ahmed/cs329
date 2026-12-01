#!/bin/sh
# Differential test of RescFlow (baseline) and RescFlow-hybrid on a list of program sets.
# Usage: eval/run_sets.sh <tag> <set>...   (sets: benchmarks heldout final_unseen tx locks sealed_v2 sealed_v3)
# Writes results/<tag>_<set>_{base,hy}.{json,txt}; prints the summary line of each.
. "$HOME/rescflow-tools/env.sh"
cd "$(dirname "$0")/.." || exit 1
tag=$1; shift
for set in "$@"; do
  case $set in
    benchmarks|heldout) pat=./$set/... ; inp="" ;;
    *) pat=./testdata/$set/... ; inp="" ; [ -f "testdata/$set/input.txt" ] && inp="--input=testdata/$set/input.txt" ;;
  esac
  for mode in base hy; do
    bin=./rescflow; [ $mode = hy ] && bin=./rescflow-hybrid
    /usr/bin/python3 eval/differential.py $bin "$pat" results --os --db --name="${tag}_${set}_${mode}" $inp > "results/${tag}_${set}_${mode}.log" 2>&1
    printf '%-14s %-4s ' "$set" "$mode"; head -1 "results/${tag}_${set}_${mode}.txt" | sed 's/.*: {/{/'
  done
done
