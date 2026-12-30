Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Automation.Provider
Imports System.Windows.Threading

' FILEDO-1904: a drive bar button (local/network/phone drive, linked computer/device, or the Devices button)
' exposes itself as a leaf UI Automation Button with Invoke, optional SelectionItem state, and temporary
' keyboard focus without becoming a Tab stop at rest.
Friend NotInheritable Class PanelDriveButton
    Inherits Button

    Private _isSelected As Boolean

    Friend ReadOnly Property IsSelectable As Boolean
    Friend Property DriveRoot As String
    Friend Property LinkedDeviceId As String

    Friend Property IsSelected As Boolean
        Get
            Return _isSelected
        End Get
        Set(value As Boolean)
            If Not IsSelectable OrElse _isSelected = value Then Return
            Dim oldValue = _isSelected
            _isSelected = value
            Dim peer = UIElementAutomationPeer.FromElement(Me)
            If peer Is Nothing Then Return
            If AutomationPeer.ListenerExists(AutomationEvents.PropertyChanged) Then
                peer.RaisePropertyChangedEvent(SelectionItemPatternIdentifiers.IsSelectedProperty, oldValue, value)
            End If
            If value AndAlso AutomationPeer.ListenerExists(AutomationEvents.SelectionItemPatternOnElementSelected) Then
                peer.RaiseAutomationEvent(AutomationEvents.SelectionItemPatternOnElementSelected)
            End If
        End Set
    End Property

    Friend Sub New(Optional selectable As Boolean = True)
        IsSelectable = selectable
        Focusable = False
        ' Implicit styles are keyed by the exact type: take the one of a plain button.
        SetResourceReference(StyleProperty, GetType(Button))
    End Sub

    Friend Sub Activate()
        If Not IsEnabled Then Throw New ElementNotEnabledException()
        OnClick()
    End Sub

    Friend Sub FocusTemporarily()
        If Not IsEnabled Then Return
        Focusable = True
        Keyboard.Focus(Me)
    End Sub

    Protected Overrides Sub OnLostKeyboardFocus(e As KeyboardFocusChangedEventArgs)
        MyBase.OnLostKeyboardFocus(e)
        Focusable = False
    End Sub

    Protected Overrides Function OnCreateAutomationPeer() As AutomationPeer
        Return New PanelDriveButtonAutomationPeer(Me)
    End Function
End Class

Friend NotInheritable Class PanelDriveButtonAutomationPeer
    Inherits ButtonAutomationPeer
    Implements IInvokeProvider, ISelectionItemProvider

    Private ReadOnly _button As PanelDriveButton

    Friend Sub New(owner As PanelDriveButton)
        MyBase.New(owner)
        _button = owner
    End Sub

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.Button
    End Function

    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Return New List(Of AutomationPeer)()
    End Function

    Protected Overrides Function IsKeyboardFocusableCore() As Boolean
        If Not _button.IsEnabled OrElse _button.Visibility <> Visibility.Visible Then Return False
        If PresentationSource.FromVisual(_button) IsNot Nothing AndAlso Not _button.IsVisible Then Return False
        Return True
    End Function

    Protected Overrides Sub SetFocusCore()
        _button.FocusTemporarily()
    End Sub

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        If patternInterface = PatternInterface.Invoke Then Return Me
        If _button.IsSelectable AndAlso patternInterface = PatternInterface.SelectionItem Then Return Me
        Return MyBase.GetPattern(patternInterface)
    End Function

    Public Sub Invoke() Implements IInvokeProvider.Invoke
        If Not IsEnabled() Then Throw New ElementNotEnabledException()
        _button.Dispatcher.BeginInvoke(DispatcherPriority.Input, New Action(Sub()
                                                                                If _button.IsEnabled Then _button.Activate()
                                                                            End Sub))
    End Sub

    Public ReadOnly Property IsSelected As Boolean Implements ISelectionItemProvider.IsSelected
        Get
            Return _button.IsSelectable AndAlso _button.IsSelected
        End Get
    End Property

    Public ReadOnly Property SelectionContainer As IRawElementProviderSimple Implements ISelectionItemProvider.SelectionContainer
        Get
            Return Nothing
        End Get
    End Property

    Public Sub [Select]() Implements ISelectionItemProvider.Select
        If Not _button.IsSelectable Then Throw New InvalidOperationException()
        _button.Activate()
    End Sub

    Public Sub AddToSelection() Implements ISelectionItemProvider.AddToSelection
        If Not _button.IsSelectable OrElse Not _button.IsSelected Then Throw New InvalidOperationException()
    End Sub

    ' One drive or device button stays selected at a time while its place is open.
    Public Sub RemoveFromSelection() Implements ISelectionItemProvider.RemoveFromSelection
        If Not _button.IsSelectable OrElse _button.IsSelected Then Throw New InvalidOperationException()
    End Sub
End Class
