package sshx

import (
	"io"

	"golang.org/x/crypto/ssh"
)

// StartPTY 在已有连接上开一个交互式终端（xterm-256color）。
// 返回标准输入（写）与合并后的输出（读）。会话结束时输出管道会被关闭。
func StartPTY(c *ssh.Client, cols, rows int) (*ssh.Session, io.WriteCloser, io.Reader, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 32
	}
	sess, err := c.NewSession()
	if err != nil {
		return nil, nil, nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		return nil, nil, nil, err
	}
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	sess.Stdin = stdinR
	sess.Stdout = stdoutW
	sess.Stderr = stdoutW
	if err := sess.Shell(); err != nil {
		sess.Close()
		stdinR.Close()
		stdoutW.Close()
		return nil, nil, nil, err
	}
	go func() {
		_ = sess.Wait()
		_ = stdoutW.Close()
		_ = stdinR.Close()
	}()
	return sess, stdinW, stdoutR, nil
}
