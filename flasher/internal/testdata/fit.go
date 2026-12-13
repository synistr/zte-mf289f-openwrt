package testdata

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
)

const (
	fdtMagic     = uint32(0xd00dfeed)
	fdtBeginNode = uint32(1)
	fdtEndNode   = uint32(2)
	fdtProp      = uint32(3)
	fdtEnd       = uint32(9)
	defaultCfg   = "config@ap.dk04.1-c1"
	loadEntry    = uint32(0x80208000)
)

// BuildFIT returns a minimal image with a real embedded device tree identity.
func BuildFIT(profile, compatible, model, kernelDesc, hashAlgo string, ramdisk bool) []byte {
	dtb := buildDTB(compatible, model)
	var stringsBlock bytes.Buffer
	strOff := func(value string) uint32 {
		off := uint32(stringsBlock.Len())
		stringsBlock.WriteString(value)
		stringsBlock.WriteByte(0)
		return off
	}
	var structure bytes.Buffer
	writeU32 := func(value uint32) { _ = binary.Write(&structure, binary.BigEndian, value) }
	pad := func() {
		for structure.Len()%4 != 0 {
			structure.WriteByte(0)
		}
	}
	begin := func(name string) {
		writeU32(fdtBeginNode)
		structure.WriteString(name)
		structure.WriteByte(0)
		pad()
	}
	end := func() { writeU32(fdtEndNode) }
	prop := func(name string, data []byte) {
		writeU32(fdtProp)
		writeU32(uint32(len(data)))
		writeU32(strOff(name))
		structure.Write(data)
		pad()
	}
	propString := func(name, value string) { prop(name, append([]byte(value), 0)) }
	propU32 := func(name string, value uint32) {
		var data [4]byte
		binary.BigEndian.PutUint32(data[:], value)
		prop(name, data[:])
	}

	begin("")
	begin("images")
	begin("kernel-1")
	propString("description", kernelDesc)
	propString("type", "kernel")
	propU32("load", loadEntry)
	propU32("entry", loadEntry)
	begin("hash-1")
	propString("algo", hashAlgo)
	end()
	end()
	begin("fdt-1")
	propString("description", "ARM OpenWrt "+profile+" device tree blob")
	propString("type", "flat_dt")
	prop("data", dtb)
	end()
	if ramdisk {
		begin("ramdisk-1")
		propString("type", "ramdisk")
		end()
	}
	end()
	begin("configurations")
	propString("default", defaultCfg)
	begin(defaultCfg)
	propString("kernel", "kernel-1")
	propString("fdt", "fdt-1")
	if ramdisk {
		propString("ramdisk", "ramdisk-1")
	}
	end()
	end()
	end()
	writeU32(fdtEnd)
	return finishFDT(structure.Bytes(), stringsBlock.Bytes())
}

func buildDTB(compatible, model string) []byte {
	var stringsBlock bytes.Buffer
	strOff := func(value string) uint32 {
		off := uint32(stringsBlock.Len())
		stringsBlock.WriteString(value)
		stringsBlock.WriteByte(0)
		return off
	}
	var structure bytes.Buffer
	writeU32 := func(value uint32) { _ = binary.Write(&structure, binary.BigEndian, value) }
	propString := func(name, value string) {
		data := append([]byte(value), 0)
		writeU32(fdtProp)
		writeU32(uint32(len(data)))
		writeU32(strOff(name))
		structure.Write(data)
		for structure.Len()%4 != 0 {
			structure.WriteByte(0)
		}
	}
	writeU32(fdtBeginNode)
	writeU32(0)
	propString("compatible", compatible)
	propString("model", model)
	writeU32(fdtEndNode)
	writeU32(fdtEnd)
	return finishFDT(structure.Bytes(), stringsBlock.Bytes())
}

func finishFDT(structure, stringsBlock []byte) []byte {
	offStruct := uint32(40)
	sizeStruct := uint32(len(structure))
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(len(stringsBlock))
	var out bytes.Buffer
	for _, value := range []uint32{fdtMagic, offStrings + sizeStrings, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct} {
		_ = binary.Write(&out, binary.BigEndian, value)
	}
	out.Write(structure)
	out.Write(stringsBlock)
	return out.Bytes()
}

// BuildSysupgrade returns a minimal OpenWrt sysupgrade tar for one profile.
func BuildSysupgrade(profile string, kernel []byte) []byte {
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	add := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	prefix := "sysupgrade-" + profile + "/"
	add(prefix+"CONTROL", []byte("BOARD="+profile+"\n"))
	add(prefix+"kernel", kernel)
	add(prefix+"root", append([]byte("hsqs"), make([]byte, 4096)...))
	_ = tw.Close()
	return out.Bytes()
}
