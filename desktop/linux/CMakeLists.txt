cmake_minimum_required(VERSION 3.16)
project(svnc_desktop_linux LANGUAGES C CXX)
if(NOT CMAKE_SYSTEM_NAME STREQUAL "Linux")
  message(FATAL_ERROR "This backend requires Linux")
endif()
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
option(SVNC_ENABLE_WAYLAND "Enable native Wayland desktop backend (ext-image-copy-capture)" ON)
option(SVNC_ENABLE_PORTAL "Enable Wayland Portal + PipeWire backend (GNOME/KDE Plasma 6)" ON)
find_package(PkgConfig REQUIRED)
pkg_check_modules(X11 REQUIRED IMPORTED_TARGET x11 xtst xfixes)
pkg_check_modules(FFMPEG REQUIRED IMPORTED_TARGET libavcodec>=59 libavutil libswscale)
find_package(JPEG REQUIRED)
find_package(ZLIB REQUIRED)
if(SVNC_ENABLE_WAYLAND)
  pkg_check_modules(WAYLAND REQUIRED IMPORTED_TARGET wayland-client xkbcommon)
  find_program(WAYLAND_SCANNER wayland-scanner REQUIRED)
endif()
if(SVNC_ENABLE_PORTAL)
  pkg_check_modules(PORTAL REQUIRED IMPORTED_TARGET libpipewire-0.3 libsystemd)
endif()
# The system LibVNCServer does not implement our noVNC encoding-50 framing.
# Build a pristine, pinned dependency with the same RFB hooks as Windows.
set(SVNC_DEPENDENCIES "${CMAKE_CURRENT_SOURCE_DIR}" CACHE PATH "Prepared dependency sources")
if(NOT EXISTS "${SVNC_DEPENDENCIES}/libvncserver/CMakeLists.txt")
  message(FATAL_ERROR "Run desktop/linux/prepare-sources.sh first (or set SVNC_DEPENDENCIES)")
endif()
set(BUILD_SHARED_LIBS OFF CACHE BOOL "" FORCE)
set(LIBVNCSERVER_INSTALL OFF CACHE BOOL "" FORCE)
foreach(feature EXAMPLES TESTS SDL GTK QT LIBSSHTUNNEL OPENSSL GNUTLS GCRYPT SASL WEBSOCKETS TIGHTVNC_FILETRANSFER FFMPEG XCB PNG LZO SYSTEMD)
  set(WITH_${feature} OFF CACHE BOOL "" FORCE)
endforeach()
set(WITH_JPEG ON CACHE BOOL "" FORCE)
set(WITH_ZLIB ON CACHE BOOL "" FORCE)
set(WITH_THREADS ON CACHE BOOL "" FORCE)
set(CMAKE_POLICY_VERSION_MINIMUM 3.5)
add_subdirectory("${SVNC_DEPENDENCIES}/libvncserver" libvncserver)
include(h264.cmake)

set(SVNC_SOURCES main.cpp x11_backend.cpp h264_encoder.cpp h264_bridge.cpp)
if(SVNC_ENABLE_WAYLAND)
  set(WL_PROTO_DIR "${CMAKE_CURRENT_BINARY_DIR}/protocols")
  file(MAKE_DIRECTORY "${WL_PROTO_DIR}")
  set(WL_PROTO_SRCS)
  set(WL_PROTO_HDRS)
  foreach(proto
      ext-foreign-toplevel-list-v1
      ext-image-capture-source-v1
      ext-image-copy-capture-v1
      ext-data-control-v1
      virtual-keyboard-unstable-v1
      wlr-virtual-pointer-unstable-v1)
    set(xml "${CMAKE_CURRENT_SOURCE_DIR}/protocols/${proto}.xml")
    set(hdr "${WL_PROTO_DIR}/${proto}-client-protocol.h")
    set(src "${WL_PROTO_DIR}/${proto}-protocol.c")
    add_custom_command(
      OUTPUT "${hdr}"
      COMMAND "${WAYLAND_SCANNER}" client-header "${xml}" "${hdr}"
      DEPENDS "${xml}"
      VERBATIM)
    add_custom_command(
      OUTPUT "${src}"
      COMMAND "${WAYLAND_SCANNER}" private-code "${xml}" "${src}"
      DEPENDS "${xml}"
      VERBATIM)
    list(APPEND WL_PROTO_HDRS "${hdr}")
    list(APPEND WL_PROTO_SRCS "${src}")
  endforeach()
  add_library(svnc_wayland_protocols STATIC ${WL_PROTO_SRCS} ${WL_PROTO_HDRS})
  target_link_libraries(svnc_wayland_protocols PRIVATE PkgConfig::WAYLAND)
  list(APPEND SVNC_SOURCES wayland_backend.cpp ${WL_PROTO_HDRS})
endif()
if(SVNC_ENABLE_PORTAL)
  list(APPEND SVNC_SOURCES portal_backend.cpp)
endif()

add_executable(svnc-desktop ${SVNC_SOURCES})
target_include_directories(svnc-desktop PRIVATE
  "${SVNC_DEPENDENCIES}/libvncserver/include"
  "${CMAKE_CURRENT_BINARY_DIR}/libvncserver/include")
target_link_libraries(svnc-desktop PRIVATE vncserver PkgConfig::X11 PkgConfig::FFMPEG)
if(SVNC_ENABLE_WAYLAND)
  target_compile_definitions(svnc-desktop PRIVATE SVNC_HAVE_WAYLAND)
  target_include_directories(svnc-desktop PRIVATE "${WL_PROTO_DIR}")
  target_link_libraries(svnc-desktop PRIVATE svnc_wayland_protocols PkgConfig::WAYLAND)
endif()
if(SVNC_ENABLE_PORTAL)
  target_compile_definitions(svnc-desktop PRIVATE SVNC_HAVE_PORTAL)
  target_link_libraries(svnc-desktop PRIVATE PkgConfig::PORTAL)
endif()
target_compile_options(svnc-desktop PRIVATE -Wall -Wextra -Wpedantic)

add_executable(h264-smoke EXCLUDE_FROM_ALL h264_smoke.cpp h264_encoder.cpp)
target_compile_definitions(h264-smoke PRIVATE SVNC_H264_TESTING)
target_link_libraries(h264-smoke PRIVATE PkgConfig::FFMPEG)
target_compile_options(h264-smoke PRIVATE -Wall -Wextra -Wpedantic)
add_executable(wayland-smoke EXCLUDE_FROM_ALL wayland_smoke.cpp)
target_compile_options(wayland-smoke PRIVATE -Wall -Wextra -Wpedantic)
install(TARGETS svnc-desktop RUNTIME DESTINATION backends/linux)
install(FILES ../COPYING DESTINATION licenses/libvncserver)
