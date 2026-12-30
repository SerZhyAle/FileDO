Option Strict On
Option Explicit On
Option Infer On

' Which half of a remote transfer is currently moving bytes.
Public Enum TransferPhase
    None = 0
    Receiving = 1
    Sending = 2
End Enum

' Thread-safe monotonic progress model for single-leg and two-leg remote transfers.
' Percent starts at -1 before planning, becomes 0..100 once planned, and never decreases.
' Speed is computed from an 8-second sliding window of (timestamp, bytes) samples.
Public NotInheritable Class TransferProgressModel

    Private Const WindowSeconds As Double = 8.0
    Private Const MinSampleIntervalMs As Double = 200.0
    Private Const MinSpeedElapsedSeconds As Double = 0.25

    Private ReadOnly _gate As New Object()
    Private _phase As TransferPhase = TransferPhase.None
    Private _legs As Integer = 1
    Private _doneFiles As Integer
    Private _totalFiles As Integer
    Private _totalSteps As Integer
    Private _doneSteps As Integer
    Private _workDone As Long
    Private _workTotal As Long
    Private _legBaseBytes As Long
    Private _percent As Integer = -1
    Private _workSpeedBps As Double = -1.0
    Private _speedBps As Double = -1.0
    Private _secondsLeft As Double = -1.0
    Private _finished As Boolean
    Private ReadOnly _samples As New List(Of Tuple(Of DateTime, Long))()

    Public Property Clock As Func(Of DateTime) = Function() DateTime.UtcNow

    Public ReadOnly Property Phase As TransferPhase
        Get
            SyncLock _gate
                Return _phase
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property PhaseKey As String
        Get
            SyncLock _gate
                Return PhaseKeyOf(_phase)
            End SyncLock
        End Get
    End Property

    Public Shared Function PhaseKeyOf(phase As TransferPhase) As String
        Select Case phase
            Case TransferPhase.Receiving : Return "receiving"
            Case TransferPhase.Sending : Return "sending"
            Case Else : Return ""
        End Select
    End Function

    Public ReadOnly Property Legs As Integer
        Get
            SyncLock _gate
                Return _legs
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property DoneFiles As Integer
        Get
            SyncLock _gate
                Return _doneFiles
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property TotalFiles As Integer
        Get
            SyncLock _gate
                Return _totalFiles
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property DoneSteps As Integer
        Get
            SyncLock _gate
                Return _doneSteps
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property TotalSteps As Integer
        Get
            SyncLock _gate
                Return _totalSteps
            End SyncLock
        End Get
    End Property

    ' File-size-equivalent bytes completed (for multi-leg transfers, scaled by 1 / _legs so total equals source file size).
    Public ReadOnly Property BytesDone As Long
        Get
            SyncLock _gate
                Dim legs = Math.Max(1, _legs)
                Dim scaledDone = _workDone \ legs
                If _workTotal > 0 Then
                    Return Math.Min(_workTotal \ legs, scaledDone)
                End If
                Return scaledDone
            End SyncLock
        End Get
    End Property

    ' File-size-equivalent total bytes (for multi-leg transfers, equals source file size rather than legs * sourceBytes).
    Public ReadOnly Property BytesTotal As Long
        Get
            SyncLock _gate
                Return _workTotal \ Math.Max(1, _legs)
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property Percent As Integer
        Get
            SyncLock _gate
                Return _percent
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property SpeedBps As Double
        Get
            SyncLock _gate
                Return _speedBps
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property SecondsLeft As Double
        Get
            SyncLock _gate
                Return _secondsLeft
            End SyncLock
        End Get
    End Property

    Public Sub BeginPlan(totalFiles As Integer, sourceBytes As Long, Optional legs As Integer = 1)
        SyncLock _gate
            _legs = Math.Max(1, legs)
            _totalFiles = Math.Max(0, totalFiles)
            _workTotal = Math.Max(0L, sourceBytes) * _legs
            _totalSteps = _totalFiles * _legs
            _doneFiles = 0
            _doneSteps = 0
            _workDone = 0
            _legBaseBytes = 0
            _phase = TransferPhase.None
            _finished = False
            _workSpeedBps = -1.0
            _speedBps = -1.0
            _secondsLeft = -1.0
            _samples.Clear()
            _samples.Add(Tuple.Create(Clock.Invoke(), 0L))
            If _totalFiles > 0 OrElse _workTotal > 0 Then
                _percent = Math.Max(_percent, 0)
            End If
        End SyncLock
    End Sub

    ' Continues a job onto a second stage (e.g., direct peer copy -> relayed fallback for unverified items)
    ' while preserving completed file/byte counts and keeping Percent strictly non-decreasing.
    Public Sub BeginContinuation(remainingFiles As Integer, remainingSourceBytes As Long, Optional legs As Integer = 1)
        SyncLock _gate
            Dim priorBytesDone = Math.Max(0L, _workDone \ Math.Max(1, _legs))
            _legs = Math.Max(1, legs)
            Dim remFiles = Math.Max(0, remainingFiles)
            Dim remBytes = Math.Max(0L, remainingSourceBytes)
            _totalFiles = _doneFiles + remFiles
            _workDone = priorBytesDone * _legs
            _workTotal = If(priorBytesDone > Long.MaxValue - remBytes, Long.MaxValue, (priorBytesDone + remBytes) * _legs)
            _doneSteps = _doneFiles * _legs
            _totalSteps = _totalFiles * _legs
            _legBaseBytes = _workDone
            _phase = TransferPhase.None
            _finished = False
            _samples.Clear()
            _samples.Add(Tuple.Create(Clock.Invoke(), _workDone))
            RecomputePercentLocked()
        End SyncLock
    End Sub

    Public Sub AddPlan(additionalFiles As Integer, additionalSourceBytes As Long, Optional legs As Integer = 1)
        SyncLock _gate
            Dim legCount = Math.Max(1, legs)
            Dim files = Math.Max(0, additionalFiles)
            Dim bytes = Math.Max(0L, additionalSourceBytes) * legCount
            _totalFiles += files
            _workTotal += bytes
            _totalSteps += files * legCount
            If _samples.Count = 0 Then _samples.Add(Tuple.Create(Clock.Invoke(), _workDone))
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    Public Sub BeginLeg(phase As TransferPhase)
        SyncLock _gate
            _phase = phase
            _legBaseBytes = _workDone
            If _samples.Count = 0 Then _samples.Add(Tuple.Create(Clock.Invoke(), _workDone))
        End SyncLock
    End Sub

    Public Sub ReportLegBytes(legBytes As Long)
        SyncLock _gate
            Dim candidate = _legBaseBytes + Math.Max(0L, legBytes)
            If _workTotal > 0 Then candidate = Math.Min(_workTotal, candidate)
            _workDone = Math.Max(_workDone, candidate)
            Dim now = Clock.Invoke()
            RecordSampleLocked(now, False)
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    Public Sub CompleteLeg(expectedLegBytes As Long)
        SyncLock _gate
            Dim candidate = _legBaseBytes + Math.Max(0L, expectedLegBytes)
            If _workTotal > 0 Then candidate = Math.Min(_workTotal, candidate)
            _workDone = Math.Max(_workDone, candidate)
            _doneSteps += 1
            Dim now = Clock.Invoke()
            RecordSampleLocked(now, True)
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    ' Thread-safe additive progress update for overlapping concurrent receive/send legs.
    Public Sub AddLegBytes(deltaBytes As Long, Optional phase As TransferPhase = TransferPhase.None)
        SyncLock _gate
            If _finished Then Return
            If phase <> TransferPhase.None Then _phase = phase
            AddBytesLocked(deltaBytes)
            Dim now = Clock.Invoke()
            RecordSampleLocked(now, False)
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    ' Completes one concurrent leg step, adding any unreported tail bytes and advancing done steps.
    Public Sub CompleteLegStep(Optional remainingBytes As Long = 0, Optional phase As TransferPhase = TransferPhase.None)
        SyncLock _gate
            If _finished Then Return
            If phase <> TransferPhase.None Then _phase = phase
            AddBytesLocked(remainingBytes)
            _doneSteps += 1
            Dim now = Clock.Invoke()
            RecordSampleLocked(now, True)
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    Private Sub AddBytesLocked(deltaBytes As Long)
        Dim delta = Math.Max(0L, deltaBytes)
        If delta <= 0L Then Return
        Dim candidate = If(_workDone > Long.MaxValue - delta, Long.MaxValue, _workDone + delta)
        If _workTotal > 0 Then candidate = Math.Min(_workTotal, candidate)
        _workDone = Math.Max(_workDone, candidate)
    End Sub

    Public Sub CompleteFile()
        SyncLock _gate
            _doneFiles += 1
            RecomputePercentLocked()
        End SyncLock
    End Sub

    Public Sub SkipRemainingBytes(skippedBytes As Long, Optional skippedSteps As Integer = 0)
        SyncLock _gate
            Dim dropBytes = Math.Max(0L, skippedBytes)
            _workTotal = Math.Max(_workDone, _workTotal - dropBytes)
            Dim dropSteps = Math.Max(0, skippedSteps)
            _totalSteps = Math.Max(_doneSteps, _totalSteps - dropSteps)
            RecomputePercentLocked()
            RecomputeEtaLocked(False)
        End SyncLock
    End Sub

    Public Sub Finish(succeeded As Boolean)
        SyncLock _gate
            _phase = TransferPhase.None
            _finished = True
            If succeeded Then
                _workDone = Math.Max(_workDone, _workTotal)
                _doneFiles = Math.Max(_doneFiles, _totalFiles)
                _doneSteps = Math.Max(_doneSteps, _totalSteps)
                _percent = 100
                _secondsLeft = 0
            End If
        End SyncLock
    End Sub

    Private Sub RecordSampleLocked(now As DateTime, force As Boolean)
        If _samples.Count = 0 Then
            _samples.Add(Tuple.Create(now, _workDone))
            Return
        End If
        Dim last = _samples(_samples.Count - 1)
        Dim elapsedMs = (now - last.Item1).TotalMilliseconds
        If elapsedMs >= MinSampleIntervalMs OrElse (force AndAlso now > last.Item1) Then
            _samples.Add(Tuple.Create(now, _workDone))
        End If
        While _samples.Count > 2 AndAlso (now - _samples(1).Item1).TotalSeconds > WindowSeconds
            _samples.RemoveAt(0)
        End While
        Dim oldest = _samples(0)
        Dim dt = (now - oldest.Item1).TotalSeconds
        Dim db = _workDone - oldest.Item2
        If dt >= MinSpeedElapsedSeconds AndAlso db > 0 Then
            Dim workRate = db / dt
            If Not Double.IsNaN(workRate) AndAlso Not Double.IsInfinity(workRate) AndAlso workRate > 0 Then
                _workSpeedBps = workRate
                _speedBps = workRate / Math.Max(1, _legs)
            End If
        End If
    End Sub

    Private Sub RecomputePercentLocked()
        Dim raw = _percent
        If _workTotal > 0 Then
            raw = CInt(Math.Min(100L, Math.Max(0L, (_workDone * 100L) \ _workTotal)))
        ElseIf _totalSteps > 0 Then
            raw = CInt(Math.Min(100L, Math.Max(0L, (_doneSteps * 100L) \ _totalSteps)))
        ElseIf _totalFiles > 0 Then
            raw = CInt(Math.Min(100L, Math.Max(0L, (_doneFiles * 100L) \ _totalFiles)))
        End If
        If raw > _percent Then _percent = raw
    End Sub

    Private Sub RecomputeEtaLocked(succeeded As Boolean)
        If _finished AndAlso succeeded Then
            _secondsLeft = 0
            Return
        End If
        If _workTotal > 0 AndAlso _workSpeedBps > 0 Then
            Dim remaining = Math.Max(0L, _workTotal - _workDone)
            Dim eta = remaining / _workSpeedBps
            If Not Double.IsNaN(eta) AndAlso Not Double.IsInfinity(eta) AndAlso eta >= 0 Then
                _secondsLeft = eta
            End If
        End If
    End Sub
End Class
