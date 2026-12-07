package torr

import (
	"errors"
	"math"
	"sort"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"server/torr/storage/manualcache"
	"server/utils"
)

type manualCachePlan struct {
	order   []int
	lengths map[int]int64
	size    int64
}

type torrentFileRange struct {
	path        string
	off, length int64
}

func torrentFileRanges(info *metainfo.Info) ([]torrentFileRange, error) {
	metaFiles := info.UpvertedFiles()
	files := make([]torrentFileRange, 0, len(metaFiles))
	var off int64
	for _, file := range metaFiles {
		if file.Length < 0 || file.Length > math.MaxInt64-off {
			return nil, errors.New("invalid torrent file length")
		}
		path := strings.Join(append([]string{info.BestName()}, file.BestPath()...), "/")
		files = append(files, torrentFileRange{path, off, file.Length})
		off += file.Length
	}
	return files, nil
}

// The position in this order defines the file ID used in Torrent.Status.
// The file ranges themselves stay in metainfo order for offset calculations.
func displayFileOrder(files []torrentFileRange) []int {
	order := make([]int, len(files))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool { return utils.CompareStrings(files[order[i]].path, files[order[j]].path) })
	return order
}

func planManualCache(info *metainfo.Info, index int, capacity int64) (manualCachePlan, error) {
	plan := manualCachePlan{lengths: make(map[int]int64)}
	if info == nil || info.PieceLength <= 0 {
		return plan, errors.New("torrent has no data pieces")
	}
	files, err := torrentFileRanges(info)
	if err != nil {
		return plan, err
	}
	if index < 0 || index > len(files) {
		return plan, errors.New("torrent file index is out of range")
	}
	order := displayFileOrder(files)
	if index > 0 {
		order = order[index-1 : index]
	}

	for _, index := range order {
		file := files[index]
		if file.length == 0 {
			continue
		}
		first, last := file.off/info.PieceLength, (file.off+file.length-1)/info.PieceLength
		if last >= int64(info.NumPieces()) {
			return plan, errors.New("torrent file exceeds its piece range")
		}
		for i := int(first); i <= int(last); i++ {
			if _, alreadySelected := plan.lengths[i]; alreadySelected {
				continue
			}
			length := info.Piece(i).Length()
			if length <= 0 {
				return plan, errors.New("invalid torrent piece length")
			}
			if length > capacity {
				return plan, manualcache.ErrCapacity
			}
			plan.order = append(plan.order, i)
			plan.lengths[i] = length
			plan.size += length
		}
	}
	return plan, nil
}

func manualFileBytes(info *metainfo.Info, pieces map[int]bool) map[int]int64 {
	if info == nil || info.PieceLength <= 0 || len(pieces) == 0 {
		return nil
	}
	files, err := torrentFileRanges(info)
	if err != nil || len(files) == 0 {
		return nil
	}
	lastFile := files[len(files)-1]
	totalLength := lastFile.off + lastFile.length
	if totalLength == 0 {
		return nil
	}

	fileIDs := make([]int, len(files))
	for i, position := range displayFileOrder(files) {
		fileIDs[position] = i + 1
	}
	// Locate the first overlapping file without walking earlier files or
	// sorting the cached pieces again on every poll.
	var cachedByFile map[int]int64
	for index, cached := range pieces {
		if !cached || index < 0 || index >= info.NumPieces() || int64(index) > (totalLength-1)/info.PieceLength {
			continue
		}
		start := int64(index) * info.PieceLength
		end := start + min(info.PieceLength, totalLength-start)
		first := sort.Search(len(files), func(i int) bool {
			return files[i].off+files[i].length > start
		})
		for fileIndex := first; fileIndex < len(files) && files[fileIndex].off < end; fileIndex++ {
			file := files[fileIndex]
			fileEnd := file.off + file.length
			overlap := min(end, fileEnd) - max(start, file.off)
			if overlap > 0 {
				if cachedByFile == nil {
					cachedByFile = make(map[int]int64)
				}
				cachedByFile[fileIDs[fileIndex]] += overlap
			}
		}
	}
	return cachedByFile
}
