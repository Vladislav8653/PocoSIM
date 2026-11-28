// sipdump — отладка: печатает SIP-пакеты (UDP, порт 5060), проходящие через интерфейс.
// Сырой сокет AF_PACKET (нужен root). Запуск: sipdump [интерфейс] [секунд]
package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"
)

func main() {
	ifname, secs := "tailscale0", 120
	if len(os.Args) > 1 {
		ifname = os.Args[1]
	}
	if len(os.Args) > 2 {
		secs, _ = strconv.Atoi(os.Args[2])
	}
	ifi, err := net.InterfaceByName(ifname)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	const ethPAll = 0x0300 // htons(ETH_P_ALL)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_DGRAM, ethPAll)
	if err != nil {
		fmt.Println("socket:", err)
		os.Exit(1)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: ethPAll, Ifindex: ifi.Index}); err != nil {
		fmt.Println("bind:", err)
		os.Exit(1)
	}
	tv := syscall.Timeval{Sec: 1}
	syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	end := time.Now().Add(time.Duration(secs) * time.Second)
	buf := make([]byte, 65536)
	fmt.Printf("слушаю %s, %d с\n", ifname, secs)
	for time.Now().Before(end) {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil || n < 28 || buf[0]>>4 != 4 || buf[9] != 17 { // только IPv4/UDP
			continue
		}
		ihl := int(buf[0]&0x0f) * 4
		sp, dp := binary.BigEndian.Uint16(buf[ihl:]), binary.BigEndian.Uint16(buf[ihl+2:])
		if sp != 5060 && dp != 5060 {
			continue
		}
		src, dst := net.IP(buf[12:16]), net.IP(buf[16:20])
		fmt.Printf("\n===== %s %s:%d -> %s:%d =====\n%s\n", time.Now().Format("15:04:05.000"), src, sp, dst, dp, buf[ihl+8:n])
	}
}
