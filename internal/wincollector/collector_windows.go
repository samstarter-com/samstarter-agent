package wincollector

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"samstarter-agent/internal/agent"
	"samstarter-agent/internal/agentapi"

	"github.com/StackExchange/wmi"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type WindowsCollector struct{}

type computerSystem struct {
	TotalPhysicalMemory uint64
	UserName            *string
}

type processor struct {
	ProcessorId       string
	DeviceID          string
	SocketDesignation string
	Manufacturer      string
}

type networkAdapter struct {
	Caption    string
	MACAddress *string
}

type operatingSystem struct {
	Caption              string
	Version              string
	MaxNumberOfProcesses uint32
	MaxProcessMemorySize uint64
	OSArchitecture       string
	BuildNumber          string
	SerialNumber         string
	SystemDirectory      string
	BootDevice           string
}

type desktopMonitor struct {
	ScreenWidth  uint32
	ScreenHeight uint32
}

type pointingDevice struct {
	Name string
}

type videoController struct {
	CurrentHorizontalResolution uint32
	CurrentVerticalResolution   uint32
}

func (WindowsCollector) Collect(ctx context.Context) (agent.Snapshot, error) {
	var snapshot agent.Snapshot
	if err := ctx.Err(); err != nil {
		return snapshot, err
	}
	queryWMI := func(label, query string, destination any) error {
		started := time.Now()
		log.Printf("inventory collector: querying %s", label)
		err := wmi.Query(query, destination)
		log.Printf("inventory collector: %s finished in %s (error=%t)", label, time.Since(started).Round(time.Millisecond), err != nil)
		return err
	}
	name, err := os.Hostname()
	if err != nil {
		return snapshot, fmt.Errorf("hostname: %w", err)
	}
	var systems []computerSystem
	if err := queryWMI("Win32_ComputerSystem", "SELECT TotalPhysicalMemory, UserName FROM Win32_ComputerSystem", &systems); err != nil {
		return snapshot, fmt.Errorf("computer system: %w", err)
	}
	if len(systems) == 0 {
		return snapshot, errors.New("computer system not found")
	}
	var processors []processor
	if err := queryWMI("Win32_Processor", "SELECT ProcessorId, DeviceID, SocketDesignation, Manufacturer FROM Win32_Processor", &processors); err != nil {
		return snapshot, fmt.Errorf("processor: %w", err)
	}
	var adapters []networkAdapter
	if err := queryWMI("Win32_NetworkAdapterConfiguration", "SELECT Caption, MACAddress FROM Win32_NetworkAdapterConfiguration WHERE MACAddress IS NOT NULL", &adapters); err != nil {
		return snapshot, fmt.Errorf("network adapters: %w", err)
	}
	var systemsOS []operatingSystem
	if err := queryWMI("Win32_OperatingSystem", "SELECT Caption, Version, MaxNumberOfProcesses, MaxProcessMemorySize, OSArchitecture, BuildNumber, SerialNumber, SystemDirectory, BootDevice FROM Win32_OperatingSystem", &systemsOS); err != nil {
		return snapshot, fmt.Errorf("operating system: %w", err)
	}
	if len(systemsOS) == 0 {
		return snapshot, errors.New("operating system not found")
	}
	started := time.Now()
	log.Print("inventory collector: reading machine-wide software registry")
	software, err := machineSoftware(ctx)
	log.Printf("inventory collector: machine-wide software registry finished in %s (error=%t)", time.Since(started).Round(time.Millisecond), err != nil)
	if err != nil {
		return snapshot, err
	}
	started = time.Now()
	log.Print("inventory collector: reading per-user software registry")
	userSoftware, err := perUserSoftware(ctx)
	log.Printf("inventory collector: per-user software registry finished in %s (error=%t)", time.Since(started).Round(time.Millisecond), err != nil)
	if err != nil {
		return snapshot, err
	}
	software = append(software, userSoftware...)
	software = deduplicateSoftware(software)
	currentOS := systemsOS[0]
	snapshot.Machine = agentapi.Machine{Name: name, ProcessorCount: runtime.NumCPU(), MemoryTotalCapacity: float64(systems[0].TotalPhysicalMemory), NetworkAdapters: []agentapi.NetworkAdapter{}}
	snapshot.Machine.Processor.Is64BitProcess = runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
	if len(processors) != 0 {
		cpu := processors[len(processors)-1]
		snapshot.Machine.Processor.ProcessorID = cpu.ProcessorId
		snapshot.Machine.Processor.DeviceID = cpu.DeviceID
		snapshot.Machine.Processor.SocketDesignation = cpu.SocketDesignation
		snapshot.Machine.Processor.Manufacturer.Name = cpu.Manufacturer
	}
	for _, adapter := range adapters {
		if adapter.MACAddress != nil {
			snapshot.Machine.NetworkAdapters = append(snapshot.Machine.NetworkAdapters, agentapi.NetworkAdapter{Caption: adapter.Caption, MacAdress: *adapter.MACAddress})
		}
	}
	sort.Slice(snapshot.Machine.NetworkAdapters, func(left, right int) bool {
		first, second := snapshot.Machine.NetworkAdapters[left], snapshot.Machine.NetworkAdapters[right]
		if first.MacAdress == second.MacAdress {
			return first.Caption < second.Caption
		}
		return first.MacAdress < second.MacAdress
	})
	var monitors []desktopMonitor
	_ = queryWMI("Win32_DesktopMonitor", "SELECT ScreenWidth, ScreenHeight FROM Win32_DesktopMonitor", &monitors)
	var pointingDevices []pointingDevice
	_ = queryWMI("Win32_PointingDevice", "SELECT Name FROM Win32_PointingDevice", &pointingDevices)
	var videoControllers []videoController
	_ = queryWMI("Win32_VideoController", "SELECT CurrentHorizontalResolution, CurrentVerticalResolution FROM Win32_VideoController", &videoControllers)

	snapshot.Machine.MonitorCount = len(monitors)
	if len(monitors) == 0 && len(videoControllers) != 0 {
		snapshot.Machine.MonitorCount = len(videoControllers)
	}
	snapshot.Machine.MonitorsSameDisplayFormat = true
	if len(monitors) > 1 {
		firstWidth, firstHeight := monitors[0].ScreenWidth, monitors[0].ScreenHeight
		for _, monitor := range monitors[1:] {
			if monitor.ScreenWidth != firstWidth || monitor.ScreenHeight != firstHeight {
				snapshot.Machine.MonitorsSameDisplayFormat = false
				break
			}
		}
	}
	snapshot.Machine.MouseButtons = mouseButtonCount()
	if snapshot.Machine.MouseButtons == 0 {
		snapshot.Machine.MouseButtons = len(pointingDevices)
	}
	if len(videoControllers) != 0 {
		if videoControllers[0].CurrentHorizontalResolution < videoControllers[0].CurrentVerticalResolution {
			snapshot.Machine.ScreenOrientation = "Portrait"
		} else {
			snapshot.Machine.ScreenOrientation = "Landscape"
		}
	}

	snapshot.Software = software
	snapshot.OperatingSystem = agentapi.OperatingSystem{Name: strings.TrimSpace(currentOS.Caption), Version: currentOS.Version, MaxNumberOfProcesses: currentOS.MaxNumberOfProcesses, MaxProcessMemorySize: currentOS.MaxProcessMemorySize, Architecture: currentOS.OSArchitecture, BuildNumber: currentOS.BuildNumber}
	snapshot.OperationMode = agentapi.OperationMode{BootMode: bootMode(currentOS.BootDevice), LogicalDrives: logicalDrives(), Secure: secureBootEnabled(), SerialNumber: currentOS.SerialNumber, SystemDirectory: currentOS.SystemDirectory}
	if systems[0].UserName != nil && *systems[0].UserName != "" {
		parts := strings.SplitN(*systems[0].UserName, `\`, 2)
		user := agentapi.User{UserName: parts[0]}
		if len(parts) == 2 {
			user.UserDomainName, user.UserName = parts[0], parts[1]
		}
		snapshot.User = &user
	}
	return snapshot, ctx.Err()
}

func machineSoftware(ctx context.Context) ([]agentapi.Software, error) {
	const path = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	var result []agentapi.Software
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		root, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.READ|view)
		if err != nil {
			return nil, fmt.Errorf("open uninstall registry: %w", err)
		}
		names, err := root.ReadSubKeyNames(-1)
		if err != nil {
			root.Close()
			return nil, fmt.Errorf("read uninstall registry: %w", err)
		}
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				root.Close()
				return nil, err
			}
			key, err := registry.OpenKey(root, name, registry.READ|view)
			if err != nil {
				root.Close()
				return nil, fmt.Errorf("open uninstall entry: %w", err)
			}
			values := make([]string, 7)
			for index, field := range []string{"DisplayName", "DisplayVersion", "InstallDate", "SystemComponent", "WindowsInstaller", "ReleaseType", "Publisher"} {
				values[index], err = registryValue(key, field)
				if err != nil {
					key.Close()
					root.Close()
					return nil, fmt.Errorf("read uninstall field %s: %w", field, err)
				}
			}
			key.Close()
			if values[0] == "" && values[1] == "" {
				continue
			}
			item := agentapi.Software{Name: values[0], Version: values[1], InstallDate: values[2], SystemComponent: values[3], WindowsInstaller: values[4], ReleaseType: values[5]}
			if values[6] != "" {
				item.Publisher = &agentapi.Publisher{Name: values[6]}
			}
			result = append(result, item)
		}
		root.Close()
	}
	return result, nil
}

func perUserSoftware(ctx context.Context) ([]agentapi.Software, error) {
	const uninstallPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	users, err := registry.OpenKey(registry.USERS, ``, registry.READ)
	if err != nil {
		return nil, fmt.Errorf("open HKEY_USERS: %w", err)
	}
	defer users.Close()
	sids, err := users.ReadSubKeyNames(-1)
	if err != nil {
		return nil, fmt.Errorf("read HKEY_USERS: %w", err)
	}
	var result []agentapi.Software
	for _, sid := range sids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			path := sid + `\` + uninstallPath
			root, err := registry.OpenKey(registry.USERS, path, registry.READ|view)
			if err != nil {
				if errors.Is(err, registry.ErrNotExist) {
					continue
				}
				return nil, fmt.Errorf("open per-user uninstall registry: %w", err)
			}
			items, err := readUninstallSoftware(root, view, ctx)
			root.Close()
			if err != nil {
				return nil, err
			}
			result = append(result, items...)
		}
	}
	return result, nil
}

func readUninstallSoftware(root registry.Key, view uint32, ctx context.Context) ([]agentapi.Software, error) {
	names, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil, fmt.Errorf("read uninstall registry: %w", err)
	}
	var result []agentapi.Software
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, err := registry.OpenKey(root, name, registry.READ|view)
		if err != nil {
			return nil, fmt.Errorf("open uninstall entry: %w", err)
		}
		values := make([]string, 7)
		for index, field := range []string{"DisplayName", "DisplayVersion", "InstallDate", "SystemComponent", "WindowsInstaller", "ReleaseType", "Publisher"} {
			values[index], err = registryValue(key, field)
			if err != nil {
				key.Close()
				return nil, fmt.Errorf("read uninstall field %s: %w", field, err)
			}
		}
		key.Close()
		if values[0] == "" && values[1] == "" {
			continue
		}
		item := agentapi.Software{Name: values[0], Version: values[1], InstallDate: values[2], SystemComponent: values[3], WindowsInstaller: values[4], ReleaseType: values[5]}
		if values[6] != "" {
			item.Publisher = &agentapi.Publisher{Name: values[6]}
		}
		result = append(result, item)
	}
	return result, nil
}

func deduplicateSoftware(items []agentapi.Software) []agentapi.Software {
	seen := make(map[string]bool)
	result := make([]agentapi.Software, 0, len(items))
	for _, item := range items {
		publisher := ""
		if item.Publisher != nil {
			publisher = item.Publisher.Name
		}
		key := strings.Join([]string{item.Name, item.Version, publisher, item.InstallDate}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, item)
	}
	return result
}

func mouseButtonCount() int {
	getSystemMetrics := windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")
	value, _, _ := getSystemMetrics.Call(43)
	if value > 0 {
		return int(value)
	}
	return 0
}

func logicalDrives() string {
	getLogicalDrives := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetLogicalDrives")
	mask, _, _ := getLogicalDrives.Call()
	if mask == 0 {
		return ""
	}
	var drives strings.Builder
	for index := 0; index < 26; index++ {
		if mask&(1<<index) != 0 {
			if drives.Len() != 0 {
				drives.WriteByte(' ')
			}
			drives.WriteByte(byte('A' + index))
			drives.WriteByte(':')
			drives.WriteByte('\\')
		}
	}
	return drives.String()
}

func bootMode(bootDevice string) string {
	if strings.TrimSpace(bootDevice) == "" {
		return "Normal"
	}
	return "Normal"
}

func secureBootEnabled() bool {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, registry.READ)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("UEFISecureBootEnabled")
	return err == nil && value == 1
}

func registryValue(key registry.Key, name string) (string, error) {
	value, _, err := key.GetStringValue(name)
	if err == nil {
		return value, nil
	}
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if !errors.Is(err, registry.ErrUnexpectedType) {
		return "", err
	}
	number, _, err := key.GetIntegerValue(name)
	if err != nil {
		return "", err
	}
	return fmt.Sprint(number), nil
}
